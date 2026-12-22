// Package wcp speaks the waveform control protocol, with which a
// waveform viewer and an editor drive each other (#76). Surfer is the
// viewer it is tested with.
//
// # Protocol
//
// The viewer is the server: Surfer listens on DefaultAddr when its
// config has wcp.autostart, or after its command wcp_server_start. The
// messages are JSON objects, each ended by one NUL byte. Both sides first
// send a greeting with the protocol version ("0"). The client then sends
// commands; the viewer answers each with one response or error, in
// order, and sends events at any time.
//
// What the code relies on beyond the message definitions
// (https://docs.surfer-project.org/src/surfer_wcp/proto.rs.html) was
// seen in recorded sessions with Surfer 0.7.0 (testdata):
//
//   - load and reload are acknowledged at once, and waveforms_loaded
//     follows when the file is read. A file that cannot be read gives no
//     event at all.
//   - load removes every item of the view; reload keeps them.
//   - add_variables with a name the file does not have is no error: the
//     answer has fewer ids. So a Client adds one variable per command.
//   - an unknown command closes the connection, and the commands of
//     Surfer's greeting are not all spelled the way it reads them
//     (cursor_set). So a Client uses only the commands of version 0 and
//     does not check that list.
//   - times are in units of the file's time scale: femtoseconds for the
//     FST files GoHard writes.
//
// # Client
//
// A Client is an immutable value: each method returns the next Client,
// the bytes to send and what happened. It reads no clock and no socket,
// so the language server's core holds it in its State and a session
// replays byte for byte (P3). The shell carries the bytes through the
// Net door of env.Env.
package wcp
