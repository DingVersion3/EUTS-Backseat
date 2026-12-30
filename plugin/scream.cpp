// The game loads fmodstudio.dll for its sound. We borrow its sound system during
// its own update call and play the screams the game uses when the coach crashes.
#include "scream.h"

#ifndef _WIN32
#include <cstdio>
bool scream_hook() { return true; }
void scream_request() { printf("SCREAM\n"); fflush(stdout); }
void scream_frame(scream_log_t) {}
#else

#include <atomic>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <windows.h>
#include "MinHook.h"

// Just the parts of FMOD Studio's C interface we use.
struct Guid { uint32_t a; uint16_t b, c; uint8_t d[8]; };
struct Placement { float position[3], velocity[3], forward[3], up[3]; };
typedef int (*Fn_System)(void *system);

static struct {
	int (*get_event_by_id)(void *system, const Guid *id, void **event);
	int (*get_event)(void *system, const char *path, void **event);
	int (*get_listener)(void *system, int index, Placement *at, void *attenuation);
	int (*create)(void *event, void **instance);
	int (*start)(void *instance);
	int (*stop)(void *instance, int mode);
	int (*release)(void *instance);
	int (*set_3d)(void *instance, Placement *at);
	int (*set_param)(void *instance, const char *name, float value, int skip_seek);
} snd;

// event:/passengers/people_inside, from the DLC's passengers.bank. It is everything
// the passengers do: chatter, grumbling, and the screams, which play while its
// "crash" setting is up. (people_inside_yellow is only quiet muttering.)
static const Guid SCREAM = {0x1e26df68, 0x6166, 0x4bef, {0x98, 0xe9, 0x90, 0x54, 0xbf, 0xf5, 0x18, 0xf4}};
static const struct { const char *name; float value; } SETTINGS[] = {
	{"crash", 1.0f},
	{"passengers", 100.0f},   // how full the coach is, 0 is silent
	{"satisfaction", 1.0f},   // keeps the grumbling out of it
	{"discomfort", 0.0f},
};
static const ULONGLONG LENGTH_MS = 3000;  // it would go on until stopped

static Fn_System g_update = nullptr;
static std::atomic<int> g_wanted(0);
static void *g_playing = nullptr;       // touched only inside the update call
static ULONGLONG g_stop_at = 0;

static SRWLOCK g_note_lock = SRWLOCK_INIT;
static char g_note[700];

static void note(const char *text)
{
	AcquireSRWLockExclusive(&g_note_lock);
	const size_t used = strlen(g_note);
	snprintf(g_note + used, sizeof(g_note) - used, "%s\n", text);
	ReleaseSRWLockExclusive(&g_note_lock);
}

static void play(void *system)
{
	char line[200];
	void *event = nullptr, *instance = nullptr;
	int r = snd.get_event_by_id(system, &SCREAM, &event);
	if (r != 0) r = snd.get_event(system, "event:/passengers/people_inside", &event);
	if (r != 0 || !event) {
		snprintf(line, sizeof(line), "[backseat] scream: sound not loaded (%d), it only exists in a coach", r);
		note(line);
		return;
	}
	r = snd.create(event, &instance);
	if (r != 0 || !instance) {
		snprintf(line, sizeof(line), "[backseat] scream: could not create it (%d)", r);
		note(line);
		return;
	}
	Placement at;  // on the listener, so it is heard from any seat or camera
	memset(&at, 0, sizeof(at));
	at.forward[2] = 1;
	at.up[1] = 1;
	snd.get_listener(system, 0, &at, nullptr);
	snd.set_3d(instance, &at);
	int bad = 0;
	for (const auto &s : SETTINGS) bad += snd.set_param(instance, s.name, s.value, 1) != 0;
	r = snd.start(instance);
	snprintf(line, sizeof(line), "[backseat] scream: played (%d, %d settings refused)", r, bad);
	note(line);
	g_playing = instance;
	g_stop_at = GetTickCount64() + LENGTH_MS;
}

static int on_update(void *system)
{
	if (g_playing && GetTickCount64() >= g_stop_at) {
		snd.stop(g_playing, 0);  // 0 = let it fade out
		snd.release(g_playing);
		g_playing = nullptr;
	}
	if (g_wanted.exchange(0) && !g_playing) play(system);
	return g_update(system);
}

template <typename T> static bool find(HMODULE dll, T &fn, const char *name)
{
	fn = (T)(void *)GetProcAddress(dll, name);
	return fn != nullptr;
}

bool scream_hook()
{
	const HMODULE dll = GetModuleHandleW(L"fmodstudio.dll");
	if (!dll) return false;
	const bool ok =
		find(dll, snd.get_event_by_id, "FMOD_Studio_System_GetEventByID") &&
		find(dll, snd.get_event, "FMOD_Studio_System_GetEvent") &&
		find(dll, snd.get_listener, "FMOD_Studio_System_GetListenerAttributes") &&
		find(dll, snd.create, "FMOD_Studio_EventDescription_CreateInstance") &&
		find(dll, snd.start, "FMOD_Studio_EventInstance_Start") &&
		find(dll, snd.stop, "FMOD_Studio_EventInstance_Stop") &&
		find(dll, snd.release, "FMOD_Studio_EventInstance_Release") &&
		find(dll, snd.set_3d, "FMOD_Studio_EventInstance_Set3DAttributes") &&
		find(dll, snd.set_param, "FMOD_Studio_EventInstance_SetParameterByName");
	void *update = (void *)GetProcAddress(dll, "?update@System@Studio@FMOD@@QEAA?AW4FMOD_RESULT@@XZ");
	if (!ok || !update) return false;
	return MH_CreateHook(update, (void *)on_update, (void **)&g_update) == MH_OK && MH_EnableHook(update) == MH_OK;
}

void scream_request() { g_wanted = 1; }

void scream_frame(scream_log_t log)
{
	char copy[sizeof(g_note)];
	AcquireSRWLockExclusive(&g_note_lock);
	memcpy(copy, g_note, sizeof(copy));
	g_note[0] = 0;
	ReleaseSRWLockExclusive(&g_note_lock);
	for (char *line = strtok(copy, "\n"); line; line = strtok(nullptr, "\n")) log(line);
}
#endif
