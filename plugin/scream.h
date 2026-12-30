// Plays the coach passengers' own scream through the game's sound system.
#pragma once
typedef void (*scream_log_t)(const char *line);
bool scream_hook();                    // call after MH_Initialize
void scream_request();
void scream_frame(scream_log_t log);   // call on the game's thread, writes log lines
