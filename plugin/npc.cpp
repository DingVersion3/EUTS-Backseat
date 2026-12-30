// The game has no way to hide one model from a plugin, so we skip its draw calls.
// DirectX 11 only, which is the game's default.
#include "npc.h"
#include "scream.h"

#ifndef _WIN32
void npc_start(npc_log_t) { scream_hook(); }
void npc_stop() {}
void npc_show(uint64_t) {}
void npc_allow(bool) {}
void npc_frame() {}
#else

#include <atomic>
#include <cstdio>
#include <windows.h>
#include <d3d11.h>
#include <dxgi1_2.h>
#include "MinHook.h"

static npc_log_t g_log = nullptr;
static std::atomic<uint64_t> g_show(0);
static std::atomic<bool> g_on(false);
static std::atomic<bool> g_allow(true);

// Written while drawing, logged later from npc_frame.
static std::atomic<unsigned> g_seen_count(0), g_seen_stride(0), g_skipped(0), g_drawn(0);

// index count -> seat + 1, or 0 for everything that isn't ours
static const unsigned ID_LIMIT = 65536;
static unsigned char g_seat_of[ID_LIMIT];
static std::atomic<int> g_grabbed(0);  // 0 waiting for a frame, 1 hooked, -1 failed
static std::atomic<int> g_hooked(0);

static void say(const char *fmt, unsigned a = 0, unsigned b = 0)
{
	char line[200];
	snprintf(line, sizeof(line), fmt, a, b);
	if (g_log) g_log(line);
}

// True when this draw is one of our NPCs and that seat is empty.
static inline bool skip(ID3D11DeviceContext *ctx, UINT count)
{
	if (count >= ID_LIMIT) return false;
	const unsigned seat = g_seat_of[count];
	if (!seat || !g_allow.load(std::memory_order_relaxed)) return false;
	if (g_seen_count.load(std::memory_order_relaxed) == 0) {
		// First sighting: note the vertex size, handy if a map DLC ever shares a count.
		ID3D11Buffer *vb = nullptr;
		UINT stride = 0, offset = 0;
		ctx->IAGetVertexBuffers(0, 1, &vb, &stride, &offset);
		if (vb) vb->Release();
		g_seen_stride = stride;
		g_seen_count = count;
	}
	const bool hide = !((g_show.load(std::memory_order_relaxed) >> (seat - 1)) & 1);
	(hide ? g_skipped : g_drawn).fetch_add(1, std::memory_order_relaxed);
	return hide;
}

typedef void (STDMETHODCALLTYPE *DrawIndexed_t)(ID3D11DeviceContext *, UINT, UINT, INT);
typedef void (STDMETHODCALLTYPE *DrawIndexedInstanced_t)(ID3D11DeviceContext *, UINT, UINT, UINT, INT, UINT);
typedef HRESULT (STDMETHODCALLTYPE *Present_t)(IDXGISwapChain *, UINT, UINT);
typedef HRESULT (STDMETHODCALLTYPE *Present1_t)(IDXGISwapChain1 *, UINT, UINT, const DXGI_PRESENT_PARAMETERS *);

// The immediate and deferred contexts can use different functions, and each
// hooked function needs its own copy of the hook.
template <int N> struct Hook {
	static DrawIndexed_t draw;
	static DrawIndexedInstanced_t instanced;
	static void STDMETHODCALLTYPE on_draw(ID3D11DeviceContext *c, UINT n, UINT start, INT base)
	{
		if (!skip(c, n)) draw(c, n, start, base);
	}
	static void STDMETHODCALLTYPE on_instanced(ID3D11DeviceContext *c, UINT n, UINT many, UINT start, INT base, UINT first)
	{
		if (!skip(c, n)) instanced(c, n, many, start, base, first);
	}
};
template <int N> DrawIndexed_t Hook<N>::draw = nullptr;
template <int N> DrawIndexedInstanced_t Hook<N>::instanced = nullptr;

static Present_t g_present = nullptr;
static Present1_t g_present1 = nullptr;

static bool hook(void *target, void *detour, void **original)
{
	const MH_STATUS s = MH_CreateHook(target, detour, original);
	if (s == MH_ERROR_ALREADY_CREATED) return true;  // same function, already covered
	return s == MH_OK && MH_EnableHook(target) == MH_OK;
}

template <int N> static bool hook_context(ID3D11DeviceContext *ctx)
{
	void **vtable = *reinterpret_cast<void ***>(ctx);
	const bool a = hook(vtable[12], (void *)&Hook<N>::on_draw, (void **)&Hook<N>::draw);
	const bool b = hook(vtable[20], (void *)&Hook<N>::on_instanced, (void **)&Hook<N>::instanced);
	return a && b;
}

// Runs once, on the first real frame, with the game's own device.
static void grab(IDXGISwapChain *swap)
{
	int expected = 0;
	if (!g_grabbed.compare_exchange_strong(expected, 1)) return;
	ID3D11Device *device = nullptr;
	if (FAILED(swap->GetDevice(__uuidof(ID3D11Device), (void **)&device)) || !device) {
		g_grabbed = -1;
		return;
	}
	bool ok = false;
	ID3D11DeviceContext *now = nullptr, *later = nullptr;
	device->GetImmediateContext(&now);
	if (now) {
		ok = hook_context<0>(now);
		now->Release();
	}
	if (ok && SUCCEEDED(device->CreateDeferredContext(0, &later)) && later) {
		hook_context<1>(later);
		later->Release();
	}
	device->Release();
	if (ok) g_hooked = 1;
	else g_grabbed = -1;
}

static HRESULT STDMETHODCALLTYPE on_present(IDXGISwapChain *swap, UINT sync, UINT flags)
{
	if (g_grabbed.load(std::memory_order_relaxed) == 0) grab(swap);
	return g_present(swap, sync, flags);
}

static HRESULT STDMETHODCALLTYPE on_present1(IDXGISwapChain1 *swap, UINT sync, UINT flags, const DXGI_PRESENT_PARAMETERS *p)
{
	if (g_grabbed.load(std::memory_order_relaxed) == 0) grab(swap);
	return g_present1(swap, sync, flags, p);
}

// Finds Present through a tiny throwaway window.
static bool hook_present()
{
	const HMODULE d3d = GetModuleHandleW(L"d3d11.dll");
	if (!d3d) return false;
	const auto create = (PFN_D3D11_CREATE_DEVICE_AND_SWAP_CHAIN)(void *)GetProcAddress(d3d, "D3D11CreateDeviceAndSwapChain");
	if (!create) return false;

	WNDCLASSW wc = {};
	wc.lpfnWndProc = DefWindowProcW;
	wc.hInstance = GetModuleHandleW(nullptr);
	wc.lpszClassName = L"backseat_probe";
	RegisterClassW(&wc);
	const HWND window = CreateWindowW(wc.lpszClassName, L"", WS_OVERLAPPEDWINDOW, 0, 0, 32, 32, nullptr, nullptr, wc.hInstance, nullptr);

	DXGI_SWAP_CHAIN_DESC desc = {};
	desc.BufferCount = 1;
	desc.BufferDesc.Width = desc.BufferDesc.Height = 32;
	desc.BufferDesc.Format = DXGI_FORMAT_R8G8B8A8_UNORM;
	desc.BufferUsage = DXGI_USAGE_RENDER_TARGET_OUTPUT;
	desc.OutputWindow = window;
	desc.SampleDesc.Count = 1;
	desc.Windowed = TRUE;

	IDXGISwapChain *swap = nullptr;
	IDXGISwapChain1 *swap1 = nullptr;
	ID3D11Device *device = nullptr;
	ID3D11DeviceContext *ctx = nullptr;
	bool ok = false;
	if (window && SUCCEEDED(create(nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr, 0, nullptr, 0, D3D11_SDK_VERSION, &desc, &swap, &device, nullptr, &ctx))) {
		void **vtable = *reinterpret_cast<void ***>(swap);
		ok = hook(vtable[8], (void *)on_present, (void **)&g_present);
		if (SUCCEEDED(swap->QueryInterface(__uuidof(IDXGISwapChain1), (void **)&swap1)) && swap1) {
			void **vtable1 = *reinterpret_cast<void ***>(swap1);
			hook(vtable1[22], (void *)on_present1, (void **)&g_present1);
			swap1->Release();
		}
	}
	if (ctx) ctx->Release();
	if (swap) swap->Release();
	if (device) device->Release();
	if (window) DestroyWindow(window);
	UnregisterClassW(wc.lpszClassName, wc.hInstance);
	return ok;
}

void npc_start(npc_log_t log)
{
	g_log = log;
	for (const NpcPart &p : NPC_PARTS) g_seat_of[p.count] = (unsigned char)(p.seat + 1);
	if (GetModuleHandleW(L"core_ets2mp.dll")) {
		say("[backseat] TruckersMP is running, NPCs and screams stay off");
		return;
	}
	if (MH_Initialize() != MH_OK) {
		say("[backseat] npc: could not start hooks");
		return;
	}
	g_on = true;
	say(scream_hook() ? "[backseat] scream: ready" : "[backseat] scream: could not reach the game's sound");
	if (hook_present()) say("[backseat] npc: waiting for the first frame");
	else say("[backseat] npc: this only works with DirectX 11, NPCs will always show");
}

void npc_stop()
{
	if (!g_on.exchange(false)) return;
	MH_DisableHook(MH_ALL_HOOKS);
	Sleep(150);  // let any draw that is inside a hook finish
	MH_Uninitialize();
	g_grabbed = 0;
	g_hooked = 0;
	g_seen_count = 0;
	g_log = nullptr;
}

void npc_show(uint64_t seats) { g_show = seats; }
void npc_allow(bool on) { g_allow = on; }

void npc_frame()
{
	if (!g_log) return;
	scream_frame(g_log);
	static int told_hook = 0;
	static unsigned told_seen = 0;
	static uint64_t told_show = 0;
	static ULONGLONG last = 0;
	const int grabbed = g_grabbed;
	if (grabbed != told_hook && (g_hooked || grabbed < 0)) {
		told_hook = grabbed;
		say(grabbed > 0 ? "[backseat] npc: drawing hooks on" : "[backseat] npc: drawing hooks FAILED");
	}
	if (g_seen_count != told_seen) {
		told_seen = g_seen_count;
		say("[backseat] npc: found one in the scene (%u indices, %u byte vertices)", told_seen, g_seen_stride);
	}
	if (g_show != told_show) {
		told_show = g_show;
		say("[backseat] npc: showing seats 0x%x%08x", (unsigned)(told_show >> 32), (unsigned)told_show);
		last = 0;
	}
	if (told_seen && GetTickCount64() - last > 30000) {
		last = GetTickCount64();
		say("[backseat] npc: draws skipped %u, let through %u", g_skipped, g_drawn);
	}
}
#endif
