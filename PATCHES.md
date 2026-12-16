# Patches on top of lirm/aeron-go

This fork is `github.com/lirm/aeron-go` at commit
[`8b05ad14e456`](https://github.com/lirm/aeron-go/commit/8b05ad14e456006a34f1b434719775a4d96d3fbc)
(pseudo-version `v0.0.0-20240606170339-8b05ad14e456`) plus the eight patches listed below, one
commit per patch. This file is the source of truth for what the fork changes and why.

The module path in `go.mod` is still `github.com/lirm/aeron-go`, so the fork is used through a
`replace` directive:

```
replace github.com/lirm/aeron-go => github.com/ushakovme/aeron-go <version>
```

## Checking that the rest matches upstream

Everything except the files named in the patches below (and this file) is identical to the base
commit. To check:

```
git remote add upstream https://github.com/lirm/aeron-go.git
git fetch upstream
git diff --stat 8b05ad14e456 HEAD
```

The output must list only these files:

```
PATCHES.md
aeron/atomic/buffer.go
aeron/atomic/release.go
aeron/atomic/release_amd64.s
aeron/atomic/release_arm64.s
aeron/atomic/release_asm.go
aeron/atomic/release_other.go
aeron/clientconductor.go
aeron/flyweight/fields.go
aeron/logbuffer/FrameDescriptor.go
aeron/logbuffer/claim.go
aeron/logbuffer/term/appender.go
aeron/logbuffer/term/appender_benchmark_test.go
aeron/logbuffer/term/appender_concurrency_test.go
aeron/logbuffer/term/publication_harness_test.go
aeron/publication.go
aeron/util/bits.go
aeron/util/util_test.go
archive/archive.go
archive/archive_aeron_test.go
archive/archive_test.go
cluster/archive_session.go
cluster/archive_session_test.go
cluster/bounded_log_adapter.go
cluster/client/aeron_cluster.go
cluster/client/aeron_cluster_test.go
cluster/client_session.go
cluster/client_session_test.go
cluster/clock_check_test.go
cluster/clustered_service_agent.go
cluster/poll_alloc_test.go
cluster/service_adapter.go
```

`git log --oneline --no-merges 8b05ad14e456..HEAD` shows the patch commits themselves.

To move to a newer upstream commit: merge it, or rebase the patch commits onto it, update the
base commit above, and run the tests of `aeron/util`, `aeron/logbuffer/term`, `archive`, `cluster` and
`cluster/client`.

Patches 1, 2 and 7 are also proposed upstream
([lirm/aeron-go#122](https://github.com/lirm/aeron-go/pull/122),
[#121](https://github.com/lirm/aeron-go/pull/121),
[#123](https://github.com/lirm/aeron-go/pull/123)). Their commits here are the commits of those
pull requests (branches `frame-length-release-store`, `fix-memcpy` and `fix/cluster-reconnect`,
merged into this fork), so an upstream that has merged them can be merged here without conflicts
in these patches. The section of a patch can be removed once upstream has it.

## Patches

Patches 1-5 are about the cost of the publication and service hot paths; patches 6 and 7 fix
failures found with a leader-kill series on a three-node cluster; patch 8 is about the pause of
the log on a snapshot.

### 1. Frame length is written without a full barrier

`aeron/logbuffer/term/appender.go`, `aeron/logbuffer/FrameDescriptor.go`,
`aeron/logbuffer/claim.go`, `aeron/atomic/buffer.go`, `aeron/atomic/release_asm.go`,
`aeron/atomic/release_amd64.s`, `aeron/atomic/release_arm64.s`, `aeron/atomic/release_other.go`.

Upstream writes the frame length twice per frame with `PutInt32Ordered` = `atomic.StoreInt32`.
On amd64 that is `XCHG`, a full barrier: the core waits until its store buffer has drained into
the cache, so a miss on the fresh term line (just read or cleaned by the driver on another core)
is paid in full. Java Aeron uses release writes in these places (`putLongOrdered`,
`frameLengthOrdered`), a plain `MOV` on x86.

- `headerWriter.write` stores `-length` (frame claimed, not yet published) with the new
  `Buffer.PutInt32StoreFence`, like `putLongOrdered` + `storeFence` in the Java `HeaderWriter`:
  later writes of the frame do not become visible before it. The driver's `TermUnblocker`
  (publication blocked for longer than the timeout) relies on that: on a zero length it scans
  forward for a non-zero word and would pad over a claimed frame whose bytes were visible before
  `-length`. amd64: `MOV` (TSO keeps the store order anyway), arm64: `STR` + `DMB ISHST`.
- `SetFrameLength` and `Claim.Commit/Abort` use the new `Buffer.PutInt32Release`. amd64: `MOV`,
  arm64: `STLR`.

Both stores are assembly functions: the compiler neither inlines the call nor moves writes
across it. Other architectures fall back to `atomic.StoreInt32`.

Test: `TestAppenderConcurrentReader` — a writer and `term.Read` on separate goroutines over every
write path (`AppendUnfragmentedMessage`, `AppendUnfragmentedMessage2`,
`AppendFragmentedMessage2`, `Claim`, padding). The test harness is in
`aeron/logbuffer/term/publication_harness_test.go`; `BenchmarkAppendWithConsumer` is in
`aeron/logbuffer/term/appender_benchmark_test.go` (see [Benchmark](#benchmark)).

Proposed upstream: [lirm/aeron-go#122](https://github.com/lirm/aeron-go/pull/122).

### 2. `util.Memcpy` copies with memmove

`aeron/util/bits.go`.

The upstream loop has a wrong bound: `i8 := length >> 3` is a number of 8-byte words, while `i`
advances in bytes, so only one eighth of the length is copied by words and the rest byte by byte
(about 190 single-byte stores for a 250-byte frame). The result is correct but slow, and such
stores fill the core's store buffer, which then hides any gain from patch 1. `Memcpy` now uses
`copy` over `unsafe.Slice` (runtime memmove).

Test: `TestMemcpy` and `BenchmarkMemcpy` (`aeron/util/util_test.go`).

Proposed upstream: [lirm/aeron-go#121](https://github.com/lirm/aeron-go/pull/121).

### 3. Exclusive publications append without `LOCK XADD`

`aeron/logbuffer/term/appender.go`, `aeron/publication.go`, `aeron/clientconductor.go`,
`aeron/flyweight/fields.go`, `aeron/atomic/release.go`, `aeron/atomic/release_asm.go`,
`aeron/atomic/release_amd64.s`, `aeron/atomic/release_arm64.s`, `aeron/atomic/release_other.go`,
`archive/archive.go`.

Upstream `AddExclusivePublication` asks the driver for an exclusive publication, but on the Go
side creates an ordinary `Publication`: the tail is advanced with `GetAndAddInt64` (`LOCK XADD`
on amd64, a full barrier). Now, like `ExclusiveTermAppender` in Java, the appender of an
exclusive publication reads the tail with a plain load and writes it with a release store
(`Int64Field.SetRelease`: `MOV` on amd64, `STLR` on arm64). `Offer`, `Offer2` and `TryClaim` of
such a publication must be called from one thread only. Adds
`Archive.AddRecordedExclusivePublication` (the counterpart of `addRecordedExclusivePublication`
in Java).

Test: `TestAppenderConcurrentReader` runs in both appender modes (`concurrent`, `exclusive`).

### 4. The service loop checks the clock once per 64 duty cycles

`cluster/clustered_service_agent.go`.

`DoWork` called `checkForClockTick`, and with it `time.Now()`, on every iteration. The clock is
only needed to poll the service adapter (the channel from the consensus module) once per
millisecond and to update the activity timestamp in the mark file once per second, while a loaded
service runs millions of iterations per second: `time.Now` took 4-6% of the service thread on a
test bench (30-50 ns per call in a VM). The clock is now read on the first iteration and then
every `clockCheckInterval` = 64 iterations, which is microseconds against the millisecond clock
step.

Test: `TestClockCheckDueEveryInterval` (`cluster/clock_check_test.go`).

### 5. Polling the log and the service adapter does not allocate

`cluster/bounded_log_adapter.go`, `cluster/service_adapter.go`,
`cluster/clustered_service_agent.go`.

`poll` passed the method value `adapter.onFragment` to `Image.BoundedPoll` and
`Subscription.Poll`. `Image` is an interface, so the closure escapes to the heap and was
allocated on every `poll` call, even with no new frames. The service loop spins idle millions of
times per second, and after patch 4 there are even more iterations. On a test bench that was 11%
of the service thread in allocation and about 6% more in GC. The handler is now created once in
`newClusteredServiceAgent` and kept in the `fragmentHandler` field.

Test: `TestBoundedLogAdapterPollDoesNotAllocate` (`cluster/poll_alloc_test.go`).

### 6. A session without a response channel does not crash the node

`cluster/client_session.go`, `cluster/clustered_service_agent.go`.

`newContainerClientSession` adds the response publication of a session on the client's channel.
When that failed — the client address in the channel (`endpoint=host:9100`) no longer resolves
because the client is gone — the error ended in a `panic` in `boundedLogAdapter`. The session
open event is in the log, so on a log replay (restart, catch-up) every node panicked at the same
place and the cluster went into a restart loop. The Java service container only logs the error in
this case. The session is now opened without a publication (with a warning in the log), and
offers to it return `NotConnected`.

Test: `TestSessionWithoutResponsePublication` (`cluster/client_session_test.go`).

### 7. The cluster client reconnects after leadership returns to a member

`cluster/client/aeron_cluster.go`. Commit `6eb01e4`,
[ushakovme/aeron-go#1](https://github.com/ushakovme/aeron-go/pull/1). Proposed upstream:
[lirm/aeron-go#123](https://github.com/lirm/aeron-go/pull/123).

The client keeps one ingress publication per member. On a new leader event it closed the
publication of the old leader, but the member in `memberByIdMap` kept a reference to it. When the
leadership later came back to that member (with three members, after two or three leader
changes), the client reused the closed publication: it never connects, so the client waited 5 s,
postponed the next attempt by 30 s and repeated that forever while the cluster was healthy. A
second flaw pushed the client into that branch: the publication to the new leader is not
connected yet in the first milliseconds, and the client gave up the session at once (the Java
client keeps the session).

Now: the closed publication is forgotten by its member too (`dropIngressPub`); a closed
publication is never reused, a new one is created (`usable`); after a new leader event the
publication has 5 s to connect and the session is kept (`ingressLost`); after a REDIRECT the
publication again has a full 5 s to connect, not the rest of the previous timeout; `Offer` and
`SendKeepAlive` return `NotConnected` without a publication.

Tests: `TestDropIngressForgetsMemberPublication`, `TestIngressLost`, `TestUsable`
(`cluster/client/aeron_cluster_test.go`). On a live three-node cluster: one session went through
8 leader changes; with the upstream client the session stopped for good after the 5th-6th leader
kill.

Not fixed: after a connect response timeout the client still waits 30 s before the next attempt.

### 8. One archive session for all snapshots of the service

`archive/archive.go`, `cluster/clustered_service_agent.go`, `cluster/archive_session.go`.

`takeSnapshot` connected a new aeron client and a new archive session (`archive.NewArchive`) for
every snapshot and closed both after it. The service thread does that while the log stands still:
on a three-node cluster the connect took 15-22 ms and the close of the client polls its conductor
with 10 ms sleeps. (The larger part of the pause there was elsewhere: the recorded publication of
the default snapshot channel, `aeron:ipc?alias=snapshot`, has the IPC term length of 64 MiB, and
the driver creates a 192 MiB log buffer for every snapshot. That is the user's channel to set,
e.g. `|term-length=4m`; this patch does not change the default.)

- `archive.NewArchiveWithAeron` opens an archive session on an aeron client the caller already has
  (like `AeronArchive.connect` with a context that does not own its client in Java); `Close` of
  such a session leaves the client open. `Archive.IsConnected` tells whether the request
  publication and the response subscription of the session are still connected.
- The agent opens the session on its own aeron client on the first snapshot and keeps it. Before a
  snapshot it checks `IsConnected` and opens a new session if the archive has dropped the old one;
  a snapshot that failed closes the session, so the next one starts on a new session.
  `ClusteredServiceAgent.Close` (new) closes the session and the agent's aeron client.
- A new recorded publication per snapshot stays, as in Java (each snapshot is its own recording).
- Before the ack the agent waits until the archive has recorded the snapshot up to the position of
  the publication (`awaitRecordingComplete`, as in Java): before, the publication was closed and
  the snapshot acked without that wait.

Tests: `TestArchiveSessionReused` (`cluster/archive_session_test.go`),
`TestCloseLeavesBorrowedAeronOpen` (`archive/archive_aeron_test.go`). Without a media driver
`TestMain` of `archive` used to skip the whole package; it now runs the tests that need no driver
(`noDriverTests`).

## Tests

None of the tests added by the patches needs a media driver:

```
go test ./aeron/util/ ./aeron/logbuffer/term/ ./archive/ ./cluster/ ./cluster/client/
```

`go test ./...` also runs `systests`, which needs a running Aeron media driver and fails without
one, the same as on the base commit.

## Benchmark

`BenchmarkAppendWithConsumer` in `aeron/logbuffer/term` compares the upstream frame write with
patches 1 and 2 one by one, with both, and with the exclusive appender of patch 3 (see the comment
in `appender_benchmark_test.go`). It does not need a media driver:

```
go test -run '^$' -bench AppendWithConsumer -count 8 ./aeron/logbuffer/term/
```
