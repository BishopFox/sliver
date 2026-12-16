# Host metrics

The server keeps the last 15 minutes of whole-host measurements in memory.
It samples once per second, including when no UI is connected. All listeners
in the same server process share one registry. A builder process serving
multiple connections samples its machine once and shares the readings.

Monitoring is enabled by default. To disable collection and ingestion on the
server, set `disable_host_metrics: true` in `server.yaml` and restart. To stop
a builder from sharing its host's counters, use `--disable-host-metrics`.
Only the local console and full operators can read metrics. Hardware and
samples are excluded from gRPC payload logs. No metric history survives a
server restart.

## Reading from a UI

The [messages](../../protobuf/clientpb/hostmetrics.proto) and
[gRPC service](../../protobuf/rpcpb/services.proto) define the contract.

- `WatchHostMetrics` returns a full snapshot first, then batches changed
  sources at one-second intervals. Replace the local source list on the
  first response. Merge later updates by `SourceID`, retaining hardware
  when that field is absent. Delete IDs listed in `RemovedSourceIDs`.
  A slow reader sees the newest state and can refresh missed history.
- `GetHostMetrics` returns one snapshot. Empty `Kinds` and `SourceIDs`
  select all nodes. If both filters are present they intersect. Use
  `IncludeHistory` for a selected chart and `IncludeGPU` for per-device
  details. Both flags default to false. A watch includes history only in
  its initial snapshot.
- `ObservedAtUnixMs` is server receipt time. `ServerTimeUnixMs` anchors
  the chart. Use a source's explicit state to distinguish a pending first
  reading, live data, five seconds without a report, a disconnected source,
  and a node that did not negotiate monitoring. An older server without
  these methods or a disabled server returns `Unimplemented`.

CPU is the busy percentage across all logical CPUs. Available RAM is total
minus used. The macOS estimate uses free plus inactive pages. Zero total
RAM means the capacity is unknown. Read and write rates use whole disks.
Network rates prefer active hardware interfaces and fall back to active
non-loopback interfaces on virtual-only hosts. OS classification of virtual
links varies. No packet contents, addresses or process lists are recorded.

Values are optional. Draw a gap for missing gauges and a real zero for
present zeroes. The first reading establishes cumulative counter baselines.
A device change or counter reset can leave rates unavailable for one interval.

## History

Each source has 900 slots keyed by the server's UTC second. Within a second
the last reading wins. Reads return 138 adjacent buckets, oldest first,
including the current partial second. Plot them on a time axis using
`StartUnixMs` and `DurationSeconds`. Refresh periodically to roll older
samples into wider buckets.

| Age | Bucket width | Buckets |
| --- | ---: | ---: |
| 10–15 minutes | 30 s | 10 |
| 5–10 minutes | 15 s | 20 |
| 1–5 minutes | 5 s | 48 |
| Last minute | 1 s | 60 |

Each gauge has its own average and maximum over present readings.
`SampleCount` counts occupied seconds in the bucket. Zero means a complete
gap. Offline sources disappear when their last sample expires.

## Reporter compatibility

A reporter advertises `sliver-host-metrics: v1` on registration. It only
starts `ReportHostMetrics` if the response header contains
`sliver-host-metrics-registration`. Pass that private value in the same
metadata key on the reporting stream. The server checks the certificate,
operator account, role and active registration. A second simultaneous
writer is rejected. The first reading on each stream includes hardware.
Send hardware again only on inventory changes.

The server accepts optional GPU inventory and readings only from registered
crackstations. Use one stable ID per physical GPU. Omit unsupported sensors
and flag unified memory so the UI can distinguish shared and dedicated RAM.
This repository has no crackstation-side collector.

Limits are 1,024 retained sources, 16 GPUs per inventory and 16 KiB per
decoded reading. Reports less than 250 ms apart are rate limited. Reaching
monitoring capacity does not prevent a node from registering.
