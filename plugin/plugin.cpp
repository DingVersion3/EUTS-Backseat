// Backseat: ETS2 plugin. Sends driving data to backseat.exe and presses
// the in-game controls that passengers voted for.
//
// Only does anything while you drive a coach (Coaches DLC / bus_job).
// Everything stays on 127.0.0.1.

#include <atomic>
#include <chrono>
#include <cmath>
#include <cstdarg>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <mutex>
#include <thread>

#ifdef _WIN32
#  define WIN32_LEAN_AND_MEAN
#  include <winsock2.h>
#  include <ws2tcpip.h>
#  include <windows.h>
#  include <cwchar>
   typedef SOCKET sock_t;
#  define close_sock closesocket
#else
#  include <arpa/inet.h>
#  include <fcntl.h>
#  include <netinet/in.h>
#  include <sys/socket.h>
#  include <unistd.h>
   typedef int sock_t;
#  define INVALID_SOCKET (-1)
#  define close_sock close
#endif

#include "npc.h"
#include "scream.h"
#include "scssdk_telemetry.h"
#include "scssdk_input.h"
#include "eurotrucks2/scssdk_eut2.h"
#include "eurotrucks2/scssdk_telemetry_eut2.h"
#include "common/scssdk_telemetry_common_gameplay_events.h"

static const int APP_PORT = 47471;     // telemetry goes here
static const int PLUGIN_PORT = 47472;  // presses arrive here

static scs_log_t g_log = nullptr;

static void logf(scs_log_type_t type, const char *fmt, ...)
{
	if (!g_log) return;
	char line[512];
	va_list args;
	va_start(args, fmt);
	vsnprintf(line, sizeof(line), fmt, args);
	va_end(args);
	g_log(type, line);
}

static int64_t now_ms()
{
	using namespace std::chrono;
	return duration_cast<milliseconds>(steady_clock::now().time_since_epoch()).count();
}

// ---- sockets ----

static bool net_start()
{
#ifdef _WIN32
	WSADATA data;
	return WSAStartup(MAKEWORD(2, 2), &data) == 0;
#else
	return true;
#endif
}

static void net_stop()
{
#ifdef _WIN32
	WSACleanup();
#endif
}

static sockaddr_in loopback(int port)
{
	sockaddr_in a;
	memset(&a, 0, sizeof(a));
	a.sin_family = AF_INET;
	a.sin_port = htons((uint16_t)port);
	a.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
	return a;
}

static sock_t udp_socket(int bind_port)
{
	sock_t s = socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP);
	if (s == INVALID_SOCKET) return s;
#ifdef _WIN32
	u_long on = 1;
	ioctlsocket(s, FIONBIO, &on);
#else
	fcntl(s, F_SETFL, fcntl(s, F_GETFL, 0) | O_NONBLOCK);
#endif
	if (bind_port) {
		sockaddr_in a = loopback(bind_port);
		if (bind(s, (sockaddr *)&a, sizeof(a)) != 0) {
			close_sock(s);
			return INVALID_SOCKET;
		}
	}
	return s;
}

// ---- starting the app ----

// The installer keeps the app in %LOCALAPPDATA%\Backseat. It closes along with the
// game, and quits by itself if it is already running.
static void start_app()
{
#ifdef _WIN32
	wchar_t folder[MAX_PATH], path[MAX_PATH + 32], line[MAX_PATH + 64];
	const DWORD n = GetEnvironmentVariableW(L"LOCALAPPDATA", folder, MAX_PATH);
	if (n == 0 || n >= MAX_PATH) return;
	swprintf(path, sizeof(path) / sizeof(*path), L"%ls\\Backseat\\backseat.exe", folder);
	if (GetFileAttributesW(path) == INVALID_FILE_ATTRIBUTES) {
		logf(SCS_LOG_TYPE_message, "[backseat] app not installed, start backseat.exe yourself");
		return;
	}
	swprintf(line, sizeof(line) / sizeof(*line), L"\"%ls\" -game %lu", path, GetCurrentProcessId());
	STARTUPINFOW start;
	PROCESS_INFORMATION app;
	memset(&start, 0, sizeof(start));
	start.cb = sizeof(start);
	const bool ok = CreateProcessW(path, line, nullptr, nullptr, FALSE, CREATE_NO_WINDOW, nullptr, nullptr, &start, &app) != 0;
	if (ok) {
		CloseHandle(app.hThread);
		CloseHandle(app.hProcess);
	}
	logf(SCS_LOG_TYPE_message, "[backseat] starting the app: %s", ok ? "ok" : "failed");
#endif
}

// ---- telemetry: game -> app ----

static sock_t g_out = INVALID_SOCKET;

// Shared with the input callback, which may run on another thread.
static std::atomic<bool> g_coach_vehicle(false);
static std::atomic<bool> g_bus_job(false);
static std::atomic<bool> g_paused(true);

static std::atomic<bool> g_truck_test(false);  // the panel's "Test in a truck"

static bool in_coach() { return g_coach_vehicle.load() || g_bus_job.load(); }
static bool bus_mode() { return in_coach() || g_truck_test.load(); }

static void npc_log(const char *line) { logf(SCS_LOG_TYPE_message, "%s", line); }

struct Live {
	float speed = 0, limit = 0, odometer = 0, satisfaction = -1;
	float ax = 0, ay = 0, az = 0;     // latest
	float px = 0, py = 0, pz = 0;     // biggest since the last packet, so short jolts are not missed
	float wear[4] = {0, 0, 0, 0};
	bool cruise = false;
};
static Live g_live;
static int64_t g_last_send = 0;

static void send_text(const char *text)
{
	if (g_out == INVALID_SOCKET) return;
	const sockaddr_in to = loopback(APP_PORT);
	sendto(g_out, text, (int)strlen(text), 0, (const sockaddr *)&to, sizeof(to));
}

// Copies a UTF-8 string into JSON, dropping control characters.
static void json_escape(char *out, size_t size, const char *in)
{
	size_t n = 0;
	for (; in && *in && n + 3 < size; ++in) {
		const unsigned char c = (unsigned char)*in;
		if (c < 0x20) continue;
		if (c == '"' || c == '\\') out[n++] = '\\';
		out[n++] = (char)c;
	}
	out[n] = 0;
}

SCSAPI_VOID on_frame_end(const scs_event_t, const void *const, const scs_context_t)
{
	npc_frame();
	const int64_t t = now_ms();
	if (t - g_last_send < 66) return;
	g_last_send = t;
	char msg[512];
	snprintf(msg, sizeof(msg),
		"{\"t\":\"tel\",\"coach\":%s,\"bus\":%s,\"job\":%s,\"paused\":%s,\"speed\":%.3f,\"limit\":%.3f,"
		"\"ax\":%.3f,\"ay\":%.3f,\"az\":%.3f,\"odo\":%.4f,\"wear\":%.5f,\"cruise\":%s,\"sat\":%.4f}",
		in_coach() ? "true" : "false", bus_mode() ? "true" : "false", g_bus_job ? "true" : "false", g_paused ? "true" : "false",
		g_live.speed, g_live.limit, g_live.px, g_live.py, g_live.pz, g_live.odometer,
		g_live.wear[0] + g_live.wear[1] + g_live.wear[2] + g_live.wear[3],
		g_live.cruise ? "true" : "false", g_live.satisfaction);
	send_text(msg);
	g_live.px = g_live.ax;
	g_live.py = g_live.ay;
	g_live.pz = g_live.az;
}

SCSAPI_VOID on_pause(const scs_event_t event, const void *const, const scs_context_t)
{
	g_paused = (event == SCS_TELEMETRY_EVENT_paused);
	g_last_send = 0;  // tell the app straight away
	on_frame_end(0, nullptr, nullptr);
}

// The three DLC coaches are vehicle.scania.touring_23, vehicle.man.lions_24 and
// vehicle.volvo.9700_23. Modded buses still count once you take a passenger job.
static bool is_coach_id(const char *id)
{
	static const char *const known[] = {"scania.touring", "man.lions", "volvo.9700"};
	for (const char *k : known)
		if (strstr(id, k)) return true;
	return false;
}

SCSAPI_VOID on_config(const scs_event_t, const void *const event_info, const scs_context_t)
{
	const scs_telemetry_configuration_t *const info = static_cast<const scs_telemetry_configuration_t *>(event_info);

	if (strcmp(info->id, SCS_TELEMETRY_CONFIG_truck) == 0) {
		const char *id = "";
		for (const scs_named_value_t *a = info->attributes; a->name; ++a)
			if (strcmp(a->name, SCS_TELEMETRY_CONFIG_ATTRIBUTE_id) == 0 && a->value.type == SCS_VALUE_TYPE_string)
				id = a->value.value_string.value;
		g_coach_vehicle = is_coach_id(id);
		npc_allow(!*id || g_coach_vehicle);
		logf(SCS_LOG_TYPE_message, "[backseat] vehicle '%s', coach: %s", id, g_coach_vehicle ? "yes" : "no");
		return;
	}

	if (strcmp(info->id, SCS_TELEMETRY_CONFIG_bus_job) != 0) return;

	// An empty attribute list means there is no bus job. Multi-stop jobs list
	// every stage; bus.stages.current says which one we are on.
	const bool active = info->attributes->name != nullptr;
	uint32_t current = 0;
	for (const scs_named_value_t *a = info->attributes; a->name; ++a)
		if (strcmp(a->name, "bus.stages.current") == 0) {
			if (a->value.type == SCS_VALUE_TYPE_u32) current = a->value.value_u32.value;
			if (a->value.type == SCS_VALUE_TYPE_s32) current = (uint32_t)a->value.value_s32.value;
		}
	const char *from = "", *to = "";
	for (const scs_named_value_t *a = info->attributes; a->name; ++a) {
		if (a->value.type != SCS_VALUE_TYPE_string) continue;
		if (a->index != SCS_U32_NIL && a->index != current) continue;
		if (strcmp(a->name, "source_stop.name") == 0) from = a->value.value_string.value;
		if (strcmp(a->name, "destination_stop.name") == 0) to = a->value.value_string.value;
	}
	g_bus_job = active;
	char f[160], d[160], msg[420];
	json_escape(f, sizeof(f), from);
	json_escape(d, sizeof(d), to);
	snprintf(msg, sizeof(msg), "{\"t\":\"job\",\"job\":%s,\"from\":\"%s\",\"to\":\"%s\"}", active ? "true" : "false", f, d);
	send_text(msg);
}

SCSAPI_VOID on_gameplay(const scs_event_t, const void *const event_info, const scs_context_t)
{
	const scs_telemetry_gameplay_event_t *const info = static_cast<const scs_telemetry_gameplay_event_t *>(event_info);
	if (!bus_mode() && strncmp(info->id, "bus_job.", 8) != 0) return;
	const char *offence = "";
	float satisfaction = -1;
	for (const scs_named_value_t *a = info->attributes; a->name; ++a) {
		if (strcmp(a->name, SCS_TELEMETRY_GAMEPLAY_EVENT_ATTRIBUTE_fine_offence) == 0 && a->value.type == SCS_VALUE_TYPE_string)
			offence = a->value.value_string.value;
		if (strcmp(a->name, "passenger.satisfaction") == 0 && a->value.type == SCS_VALUE_TYPE_float)
			satisfaction = a->value.value_float.value;
	}
	char id[80], off[80], msg[320];
	json_escape(id, sizeof(id), info->id);
	json_escape(off, sizeof(off), offence);
	snprintf(msg, sizeof(msg), "{\"t\":\"event\",\"id\":\"%s\",\"offence\":\"%s\",\"sat\":%.4f}", id, off, satisfaction);
	send_text(msg);
}

SCSAPI_VOID store_float(const scs_string_t, const scs_u32_t, const scs_value_t *const value, const scs_context_t context)
{
	*static_cast<float *>(context) = value ? value->value_float.value : 0.0f;
}

SCSAPI_VOID store_satisfaction(const scs_string_t, const scs_u32_t, const scs_value_t *const value, const scs_context_t)
{
	g_live.satisfaction = value ? value->value_float.value : -1.0f;
}

SCSAPI_VOID store_cruise(const scs_string_t, const scs_u32_t, const scs_value_t *const value, const scs_context_t)
{
	g_live.cruise = value && value->value_float.value > 0.1f;
}

static void keep_peak(float &peak, float v)
{
	if (std::fabs(v) > std::fabs(peak)) peak = v;
}

SCSAPI_VOID store_accel(const scs_string_t, const scs_u32_t, const scs_value_t *const value, const scs_context_t)
{
	if (!value) return;
	const scs_value_fvector_t &v = value->value_fvector;
	g_live.ax = v.x;
	g_live.ay = v.y;
	g_live.az = v.z;
	keep_peak(g_live.px, v.x);
	keep_peak(g_live.py, v.y);
	keep_peak(g_live.pz, v.z);
}

SCSAPI_RESULT scs_telemetry_init(const scs_u32_t version, const scs_telemetry_init_params_t *const params)
{
	// 1.01 adds the gameplay events (fines, job completed) we need.
	if (version != SCS_TELEMETRY_VERSION_1_01) return SCS_RESULT_unsupported;
	const scs_telemetry_init_params_v101_t *const p = static_cast<const scs_telemetry_init_params_v101_t *>(params);
	g_log = p->common.log;

	if (strcmp(p->common.game_id, SCS_GAME_ID_EUT2) != 0) {
		logf(SCS_LOG_TYPE_warning, "[backseat] coaches only exist in ETS2, staying off in this game");
		return SCS_RESULT_unsupported;
	}

	const bool events_ok =
		p->register_for_event(SCS_TELEMETRY_EVENT_frame_end, on_frame_end, nullptr) == SCS_RESULT_ok &&
		p->register_for_event(SCS_TELEMETRY_EVENT_paused, on_pause, nullptr) == SCS_RESULT_ok &&
		p->register_for_event(SCS_TELEMETRY_EVENT_started, on_pause, nullptr) == SCS_RESULT_ok &&
		p->register_for_event(SCS_TELEMETRY_EVENT_configuration, on_config, nullptr) == SCS_RESULT_ok &&
		p->register_for_event(SCS_TELEMETRY_EVENT_gameplay, on_gameplay, nullptr) == SCS_RESULT_ok;
	if (!events_ok) {
		logf(SCS_LOG_TYPE_error, "[backseat] could not register for game events");
		return SCS_RESULT_generic_error;
	}

	g_live = Live();
	const scs_u32_t none = SCS_TELEMETRY_CHANNEL_FLAG_no_value;
	p->register_for_channel(SCS_TELEMETRY_TRUCK_CHANNEL_speed, SCS_U32_NIL, SCS_VALUE_TYPE_float, none, store_float, &g_live.speed);
	p->register_for_channel(SCS_TELEMETRY_TRUCK_CHANNEL_navigation_speed_limit, SCS_U32_NIL, SCS_VALUE_TYPE_float, none, store_float, &g_live.limit);
	p->register_for_channel(SCS_TELEMETRY_TRUCK_CHANNEL_odometer, SCS_U32_NIL, SCS_VALUE_TYPE_float, none, store_float, &g_live.odometer);
	p->register_for_channel(SCS_TELEMETRY_TRUCK_CHANNEL_cruise_control, SCS_U32_NIL, SCS_VALUE_TYPE_float, none, store_cruise, nullptr);
	p->register_for_channel(SCS_TELEMETRY_TRUCK_CHANNEL_wear_engine, SCS_U32_NIL, SCS_VALUE_TYPE_float, none, store_float, &g_live.wear[0]);
	p->register_for_channel(SCS_TELEMETRY_TRUCK_CHANNEL_wear_cabin, SCS_U32_NIL, SCS_VALUE_TYPE_float, none, store_float, &g_live.wear[1]);
	p->register_for_channel(SCS_TELEMETRY_TRUCK_CHANNEL_wear_chassis, SCS_U32_NIL, SCS_VALUE_TYPE_float, none, store_float, &g_live.wear[2]);
	p->register_for_channel(SCS_TELEMETRY_TRUCK_CHANNEL_wear_wheels, SCS_U32_NIL, SCS_VALUE_TYPE_float, none, store_float, &g_live.wear[3]);
	p->register_for_channel(SCS_TELEMETRY_TRUCK_CHANNEL_local_linear_acceleration, SCS_U32_NIL, SCS_VALUE_TYPE_fvector, SCS_TELEMETRY_CHANNEL_FLAG_each_frame, store_accel, nullptr);

	// The game's own passenger score, 0-1 (new in 1.62).
	const bool found = p->register_for_channel("bus_job.average_satisfaction", SCS_U32_NIL, SCS_VALUE_TYPE_float, none, store_satisfaction, nullptr) == SCS_RESULT_ok;
	logf(SCS_LOG_TYPE_message, "[backseat] live satisfaction channel: %s", found ? "yes" : "not found");

	if (net_start()) g_out = udp_socket(0);
	if (g_out == INVALID_SOCKET) logf(SCS_LOG_TYPE_error, "[backseat] no socket, the app will not see the game");
	g_paused = true;
	npc_start(npc_log);
	start_app();
	logf(SCS_LOG_TYPE_message, "[backseat] ready");
	return SCS_RESULT_ok;
}

SCSAPI_VOID scs_telemetry_shutdown(void)
{
	npc_stop();
	send_text("{\"t\":\"bye\"}");
	if (g_out != INVALID_SOCKET) close_sock(g_out);
	g_out = INVALID_SOCKET;
	g_coach_vehicle = false;
	g_bus_job = false;
	g_paused = true;
	net_stop();
}

// ---- input: app -> game ----

// Names match the mixes in controls.sii that accept "semantical" input.
struct Control { const char *name; const char *label; bool analog; };
static const Control CONTROLS[] = {
	{"horn", "Horn", false},
	{"lighthorn", "Light horn", false},
	{"wipers", "Wipers", false},
	{"radionext", "Next station", false},
	{"flasher4way", "Hazard lights", false},
	{"light", "Lights", false},
	{"lookleft", "Look left", false},
	{"cam1", "Interior camera", false},
	{"cam3", "Top down camera", false},
	{"engine", "Engine", false},
	{"abackward", "Brake", true},
	{"steering", "Steering", true},
};
static const int CONTROL_COUNT = sizeof(CONTROLS) / sizeof(CONTROLS[0]);
static const int MAX_HOLD_MS = 3000;  // nothing is ever held longer than this

struct Held { float value; float reported; int64_t start, end; };
static Held g_held[CONTROL_COUNT];
static int g_scan = 0;
static sock_t g_in = INVALID_SOCKET;
static scs_input_device_input_t g_inputs[CONTROL_COUNT];

static void release_all()
{
	for (Held &h : g_held) h.start = h.end = 0;
}

// The app talks to us on its own thread, so this keeps working while the game
// is in the background.
//   press <control> <hold ms> <value 0-1 or -1..1> <delay ms>
//   release
//   scream
//   npc <seats, hex bits> <1 = allow in a truck>     (repeated; silence hides everyone)
static std::mutex g_lock;  // guards g_held
static std::thread g_listener;
static std::atomic<bool> g_listening(false);

static void handle(const char *buf, int64_t t)
{
	unsigned long long seats = 0;
	int test = 0;
	if (sscanf(buf, "npc %llx %d", &seats, &test) == 2) {
		g_truck_test = test == 1;
		npc_show(bus_mode() ? seats : 0);
		return;
	}
	if (strcmp(buf, "scream") == 0) {
		if (bus_mode() && !g_paused) scream_request();
		return;
	}
	std::lock_guard<std::mutex> hold_lock(g_lock);
	if (strcmp(buf, "release") == 0) { release_all(); return; }
	char name[32];
	int hold = 0, delay = 0;
	float value = 1;
	if (sscanf(buf, "press %31s %d %f %d", name, &hold, &value, &delay) != 4) return;
	if (!bus_mode() || g_paused) return;  // bus mode only, enforced here too
	if (!(value >= -1.0f && value <= 1.0f)) return;
	if (hold < 50) hold = 50;
	if (hold > MAX_HOLD_MS) hold = MAX_HOLD_MS;
	if (delay < 0) delay = 0;
	if (delay > 8000) delay = 8000;
	for (int c = 0; c < CONTROL_COUNT; ++c) {
		if (strcmp(name, CONTROLS[c].name) != 0) continue;
		g_held[c].value = CONTROLS[c].analog ? value : 1.0f;
		g_held[c].start = t + delay;
		g_held[c].end = t + delay + hold;
	}
}

static void listen_loop()
{
	int64_t heard = now_ms();
	char buf[256];
	while (g_listening) {
		const int n = (int)recv(g_in, buf, sizeof(buf) - 1, 0);
		const int64_t t = now_ms();
		if (n > 0) {
			buf[n] = 0;
			if (strncmp(buf, "npc ", 4) == 0) heard = t;
			handle(buf, t);
			continue;
		}
		if (t - heard > 3000) {  // the app is gone
			g_truck_test = false;
			npc_show(0);
			heard = t;
		}
		std::this_thread::sleep_for(std::chrono::milliseconds(15));
	}
}

SCSAPI_RESULT on_input(scs_input_event_t *const event, const scs_u32_t flags, const scs_context_t)
{
	static int64_t t = 0;
	std::lock_guard<std::mutex> hold_lock(g_lock);
	if (flags & SCS_INPUT_EVENT_CALLBACK_FLAG_first_after_activation) {
		// The game forgets our state while the device is inactive.
		release_all();
		for (Held &h : g_held) h.reported = 0;
	}
	if (flags & SCS_INPUT_EVENT_CALLBACK_FLAG_first_in_frame) {
		t = now_ms();
		g_scan = 0;
		if (!bus_mode() || g_paused) release_all();
	}
	for (; g_scan < CONTROL_COUNT; ++g_scan) {
		Held &h = g_held[g_scan];
		const float want = (h.end && t >= h.start && t < h.end) ? h.value : 0.0f;
		if (want == h.reported) continue;
		h.reported = want;
		event->input_index = (scs_u32_t)g_scan;
		if (CONTROLS[g_scan].analog) event->value_float.value = want;
		else event->value_bool.value = want != 0.0f;
		++g_scan;
		return SCS_RESULT_ok;
	}
	return SCS_RESULT_not_found;
}

SCSAPI_RESULT scs_input_init(const scs_u32_t version, const scs_input_init_params_t *const params)
{
	if (version != SCS_INPUT_VERSION_1_00) return SCS_RESULT_unsupported;
	const scs_input_init_params_v100_t *const p = static_cast<const scs_input_init_params_v100_t *>(params);
	if (!g_log) g_log = p->common.log;
	if (strcmp(p->common.game_id, SCS_GAME_ID_EUT2) != 0) return SCS_RESULT_unsupported;

	if (net_start()) g_in = udp_socket(PLUGIN_PORT);
	if (g_in == INVALID_SOCKET) {
		logf(SCS_LOG_TYPE_error, "[backseat] port %d is taken, pranks are off", PLUGIN_PORT);
		return SCS_RESULT_generic_error;
	}
	memset(g_held, 0, sizeof(g_held));
	memset(g_inputs, 0, sizeof(g_inputs));
	for (int i = 0; i < CONTROL_COUNT; ++i) {
		g_inputs[i].name = CONTROLS[i].name;
		g_inputs[i].display_name = CONTROLS[i].label;
		g_inputs[i].value_type = CONTROLS[i].analog ? SCS_VALUE_TYPE_float : SCS_VALUE_TYPE_bool;
	}
	scs_input_device_t device;
	memset(&device, 0, sizeof(device));
	device.name = "backseat";
	device.display_name = "Backseat passengers";
	device.type = SCS_INPUT_DEVICE_TYPE_semantical;
	device.input_count = CONTROL_COUNT;
	device.inputs = g_inputs;
	device.input_event_callback = on_input;
	if (p->register_device(&device) != SCS_RESULT_ok) {
		logf(SCS_LOG_TYPE_error, "[backseat] the game refused the input device, pranks are off");
		close_sock(g_in);
		g_in = INVALID_SOCKET;
		return SCS_RESULT_generic_error;
	}
	g_listening = true;
	g_listener = std::thread(listen_loop);
	return SCS_RESULT_ok;
}

SCSAPI_VOID scs_input_shutdown(void)
{
	g_listening = false;
	if (g_listener.joinable()) g_listener.join();
	if (g_in != INVALID_SOCKET) close_sock(g_in);
	g_in = INVALID_SOCKET;
	net_stop();
}
