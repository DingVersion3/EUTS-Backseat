# Backseat

Twitch viewers ride in your coach in Euro Truck Simulator 2. They type `!board` in chat and
a passenger appears in an empty seat. They can scream, and rate your driving.

## What you need

- Windows, with Euro Truck Simulator 2 from Steam and the **Coaches** DLC
- DirectX 11 (the game's default)

Made for ETS2 1.62. It only does anything while you drive a coach. It stays off in TruckersMP.

## Install

1. Close ETS2.
2. Download `backseat.exe` from Releases and run it. Windows may say it protected your PC,
   because the app isn't signed. Click **More info**, then **Run anyway**.
3. A page opens in your browser. Click **Install**, then type your Twitch channel name. There is no login.
4. Click **Show the overlay file** and drag that file into OBS.
5. Start ETS2 and press **OK** on the message about advanced SDK features.
6. Before you load your profile, open **Mod Manager** and double-click **Backseat** to turn it on.

That's it. From now on Backseat starts and closes by itself with the game. To change settings
while you play, open `http://127.0.0.1:4747` or run `backseat.exe` again.

It works in coaches you already own and in quick jobs, and it doesn't change your saves.

## Chat commands

| Command | What it does |
| --- | --- |
| `!board` | take a seat |
| `!leave` | get off |
| `!scream` | play the game's own passenger scream (the streamer can turn this off) |
| `!satisfied` / `!unsatisfied` | rate the driving, shown on the overlay |
| `!kick name` | mods: throw a passenger off |

## If something is wrong

- **It asks for an update.** ETS2 updated. Close the game and click **Update**.
- **Every seat is always full.** The mod is on but the plugin isn't running. Click **Install again** under
  Repair or uninstall, and check that the game uses DirectX 11.
- **Nobody shows up.** Check that Backseat is turned on in Mod Manager.
- **No screams.** The game is silent while you're in another window. Also check the interior volume.

To remove it, click **Uninstall** under Repair or uninstall.

## How it works

No game files are shared here. The installer builds the mod on your PC from your own copy of the
DLC: it adds seated passengers to the coaches' carpet and curtain models, and makes the game's own
passengers invisible so every seat is free. The plugin then hides each passenger until a viewer boards.

- `app/`: the app, installer, control panel and overlay (Go)
- `app/build.go`: builds the mod
- `plugin/`: runs inside the game (C++)
- `plugin/test/fake_game.cpp`: a pretend ETS2 for testing on Linux

Everything stays on your PC. The app only reads public chat, and only listens on 127.0.0.1.

To build it, install Go 1.24 or newer and zig (`pip install ziglang`), then run `./build.sh`.
The result is `dist/backseat.exe`.

## Credits

SCS Telemetry SDK 1.16 (MIT, `plugin/sdk/sdk_license.txt`), MinHook (BSD 2-Clause, in `plugin/minhook`),
Barlow font (OFL, `app/web/FONT-LICENSE.txt`). Not affiliated with SCS Software or Twitch.
