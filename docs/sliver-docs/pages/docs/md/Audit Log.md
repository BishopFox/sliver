Sliver's audit log records server-side unary gRPC requests, including multiplayer operator requests, plus session and beacon registrations. It supports after-action analysis, but request entries are written before execution and do not confirm success. Client-only actions and interactive command input (e.g., within `shell`) are not recorded in the audit log.

The server writes the audit log to `logs/audit.json` under [`SLIVER_ROOT_DIR`](/docs?name=Environment+Variables). The default path is `~/.sliver/logs/audit.json`.

By default, the audit log rotates at 50 MB and retains up to 20 compressed backups for up to 90 days. The rotation settings under `logs` in [server.yaml](/docs?name=Configuration+Files) apply to `audit.json`, `sliver.log`, and `sliver.json`. [Console recordings](/docs?name=Troubleshooting#client-logs) have separate storage and retention rules.

#### Parsing Audit Logs

The audit log uses a newline delimited (one object per line), nested-JSON format. A simplified RPC entry is shown below:

```
{"level":"info","msg":"{\"request\":\"{\\\"Port\\\":8888}\",\"method\":\"/rpcpb.SliverRPC/StartMTLSListener\"}","time":"2021-06-16T10:22:54-05:00"}
```

**NOTE:** Due to limitations in the logging APIs the audit log contains nested JSON objects that may require additional parsing.

The top level JSON should always contain:

- `level` - RPC requests have the value `info`. Registration events have the value `warning`. A filter for the exact string `warn` will miss registrations.
- `msg` - A JSON object encoded as a string. RPC entries contain `request` (another JSON-encoded string), `method`, `user`, `remote_ip`, and optional `session` or `beacon` details. Registration events instead contain `Session` or `Beacon` and `Register`, without `request` or `method`.
- `time` - The server's timestamp of the log entry
