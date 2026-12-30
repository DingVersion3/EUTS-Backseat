// A stand-in for ETS2 (Linux): loads the plugin and plays a scripted session.
// Prints every control the plugin presses. Usage: fake_game <plugin.so> <eut2|ats>
#include <dlfcn.h>
#include <unistd.h>
#include <cstdio>
#include <cstring>
#include <map>
#include <string>
#include <vector>
#include "scssdk_telemetry.h"
#include "scssdk_input.h"
#include "eurotrucks2/scssdk_telemetry_eut2.h"

struct Ev { scs_telemetry_event_callback_t f; scs_context_t c; };
struct Ch { scs_telemetry_channel_callback_t f; scs_context_t c; scs_value_type_t t; };
static std::map<unsigned, Ev> events;
static std::map<std::string, Ch> channels;
static scs_input_device_t device;
static std::vector<std::string> names;
static std::vector<bool> analog;

SCSAPI_VOID log_(const scs_log_type_t, const scs_string_t m) { printf("LOG %s\n", m); }
SCSAPI_RESULT reg_ev(const scs_event_t e, const scs_telemetry_event_callback_t f, const scs_context_t c) { events[e] = {f, c}; return SCS_RESULT_ok; }
SCSAPI_RESULT unreg_ev(const scs_event_t) { return SCS_RESULT_ok; }
SCSAPI_RESULT reg_ch(const scs_string_t n, const scs_u32_t, const scs_value_type_t t, const scs_u32_t, const scs_telemetry_channel_callback_t f, const scs_context_t c) {
	if (strncmp(n, "bus_job.", 8) == 0) return SCS_RESULT_not_found;  // worst case
	channels[n] = {f, c, t}; return SCS_RESULT_ok;
}
SCSAPI_RESULT unreg_ch(const scs_string_t, const scs_u32_t, const scs_value_type_t) { return SCS_RESULT_ok; }
SCSAPI_RESULT reg_dev(const scs_input_device_t *d) {
	device = *d;
	for (unsigned i = 0; i < d->input_count; ++i) { names.push_back(d->inputs[i].name); analog.push_back(d->inputs[i].value_type == SCS_VALUE_TYPE_float); }
	return SCS_RESULT_ok;
}

static void fire(unsigned e, const void *info) { if (events.count(e)) events[e].f(e, info, events[e].c); }
static void set(const char *n, float x, float z = 0, bool vec = false) {
	scs_value_t v; memset(&v, 0, sizeof v);
	if (vec) { v.type = SCS_VALUE_TYPE_fvector; v.value_fvector = {x, 0, z}; } else { v.type = SCS_VALUE_TYPE_float; v.value_float.value = x; }
	channels.at(n).f(n, SCS_U32_NIL, &v, channels.at(n).c);
}
static scs_named_value_t str(const char *n, unsigned i, const char *s) { scs_named_value_t a; memset(&a, 0, sizeof a); a.name = n; a.index = i; a.value.type = SCS_VALUE_TYPE_string; a.value.value_string.value = s; return a; }
static scs_named_value_t u32(const char *n, unsigned x) { scs_named_value_t a; memset(&a, 0, sizeof a); a.name = n; a.index = SCS_U32_NIL; a.value.type = SCS_VALUE_TYPE_u32; a.value.value_u32.value = x; return a; }
static scs_named_value_t end() { scs_named_value_t a; memset(&a, 0, sizeof a); return a; }
static void config(const char *id, const scs_named_value_t *a) { scs_telemetry_configuration_t c{id, a}; fire(SCS_TELEMETRY_EVENT_configuration, &c); }

static float odo = 5000;
static void drive(double secs, float speed, float az = 0) {
	for (int i = 0; i < secs * 60; ++i) {
		set("truck.speed", speed); set("truck.navigation.speed.limit", 25);
		odo += speed / 60 / 1000; set("truck.odometer", odo);
		set("truck.local.acceleration.linear", 0, i == 30 ? az : 0, true);  // a one-frame jolt
		fire(SCS_TELEMETRY_EVENT_frame_end, nullptr);
		if (device.input_event_callback) {
			scs_u32_t flags = SCS_INPUT_EVENT_CALLBACK_FLAG_first_in_frame;
			static bool first = true;
			if (first) { flags |= SCS_INPUT_EVENT_CALLBACK_FLAG_first_after_activation; first = false; }
			scs_input_event_t e; int guard = 0;
			for (memset(&e, 0, sizeof e); device.input_event_callback(&e, flags, device.callback_context) == SCS_RESULT_ok && ++guard < 100; flags = 0)
				printf("INPUT %s %.2f\n", names[e.input_index].c_str(), analog[e.input_index] ? e.value_float.value : (float)e.value_bool.value);
		}
		usleep(16000);
	}
	fflush(stdout);
}

int main(int, char **argv) {
	void *lib = dlopen(argv[1], RTLD_NOW);
	if (!lib) { puts(dlerror()); return 1; }
	auto tinit = (scs_result_t (*)(scs_u32_t, const scs_telemetry_init_params_t *))dlsym(lib, "scs_telemetry_init");
	auto iinit = (scs_result_t (*)(scs_u32_t, const scs_input_init_params_t *))dlsym(lib, "scs_input_init");
	scs_telemetry_init_params_v101_t t; memset(&t, 0, sizeof t);
	t.common = {"Game", argv[2], SCS_MAKE_VERSION(1, 21), 0, log_};
	t.register_for_event = reg_ev; t.unregister_from_event = unreg_ev; t.register_for_channel = reg_ch; t.unregister_from_channel = unreg_ch;
	scs_input_init_params_v100_t in; memset(&in, 0, sizeof in);
	in.common = t.common; in.register_device = reg_dev;
	const int a = tinit(SCS_TELEMETRY_VERSION_1_01, &t), b = iinit(SCS_INPUT_VERSION_1_00, &in);
	printf("INIT %d %d\n", a, b); fflush(stdout);
	if (a || b) return 0;

	const scs_named_value_t truck[] = {str("id", SCS_U32_NIL, "vehicle.scania.s_2016"), end()};
	const scs_named_value_t coach[] = {str("id", SCS_U32_NIL, "vehicle.volvo.9700_23"), end()};
	const scs_named_value_t none[] = {end()};
	const scs_named_value_t job[] = {u32("bus.stages.count", 2), u32("bus.stages.current", 1), str("bus_job.market", SCS_U32_NIL, "company_job"),
		str("source_stop.name", 0, "Copenhagen"), str("destination_stop.name", 0, "Trelleborg"),
		str("source_stop.name", 1, "Trelleborg"), str("destination_stop.name", 1, "Malm\xc3\xb6 \"C\""), end()};
	puts("PHASE truck"); config("truck", truck); fire(SCS_TELEMETRY_EVENT_started, nullptr); drive(4, 20);
	puts("PHASE coach"); config("truck", coach); config("bus_job", job); drive(85, 20, 7);
	puts("PHASE done");
	scs_named_value_t sat = str("passenger.satisfaction", SCS_U32_NIL, ""); sat.value.type = SCS_VALUE_TYPE_float; sat.value.value_float.value = 0.83f;
	const scs_named_value_t res[] = {sat, end()};
	scs_telemetry_gameplay_event_t g{"bus_job.completed", res};
	fire(SCS_TELEMETRY_EVENT_gameplay, &g); config("bus_job", none); drive(3, 0);
	puts("PHASE truck again"); config("truck", truck); drive(4, 20);
	((void (*)())dlsym(lib, "scs_input_shutdown"))(); ((void (*)())dlsym(lib, "scs_telemetry_shutdown"))();
	puts("EXIT");
}
