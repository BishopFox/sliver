### Server logs

The server writes logs under `~/.sliver/logs/` by default. [`SLIVER_ROOT_DIR`](/docs?name=Environment+Variables) sets the server root.

- `sliver.log` and `sliver.json` contain server events in text and JSON formats.
- `audit.json` is the [audit log](/docs?name=Audit+Log) of unary RPC requests and registration events.
- `console.log` contains diagnostics from the built-in console.
- `clients/<client>/` contains console logs and recordings received from clients.

The server log level defaults to `INFO`. For more detail, the [server configuration file](/docs?name=Configuration+Files) also supports `DEBUG` (5).

The configured rotation policy covers `sliver.log`, `sliver.json`, and `audit.json`. The server rotates client logs and recordings separately when they exceed 50 MB and compresses the rotated files. The configured backup count and age limits do not apply to those files.

### Client logs

The client uses [`SLIVER_CLIENT_ROOT_DIR`](/docs?name=Environment+Variables), which defaults to `~/.sliver-client/`. Paths below are relative to that directory.

- `sliver-client.log` contains client process diagnostics.
- `logs/console/` contains timestamped JSON logs of console commands. Interactive consoles also record terminal output in `asciicast_*.log` files.
- `logs/mcp/` contains MCP logs when the MCP server runs.

**Console logging is on by default** (`console_logs: true` in `tui-settings.yaml`). The console saves commands and interactive recordings locally and attempts to stream both to the server. These files can include sensitive arguments and output. Review both copies when managing retention, and redact sensitive data before sharing logs.

## Implant Troubleshooting

If you need to trouble shoot an issue (connectivity, etc) with an implant try generating it with the `--debug` flag.
