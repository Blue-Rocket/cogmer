# The systemd sandbox and gVisor on the measurement droplet, 2026-11-28

Material for the open item "A hosted machine's cost is measured for one daemon over minutes" in
`docs/open.md`. Delete this with it.

A daemon in the systemd sandbox in which D-363 (a hosted user's daemon runs under an account of its own in a systemd sandbox on an ordinary virtual machine) runs hosted machines costs what a bare daemon costs: the same
memory, CPU, delivery time within measurement noise, and a start about 0.035s slower. Every option of the sandbox
applied, and none stopped the daemon from working. A daemon under gVisor's systrap platform with no rooms held 12MB
to 19MB more PSS than a bare daemon and took 12 to 17 CPU seconds an hour more, and its system calls cost about 8
times the host's. gVisor's KVM platform runs on this droplet, at about 1.5 times the host's cost for each system
call, and with no less memory.

## What was run

The runs were made on 2026-11-28 from 21:07 to 23:07 UTC on the droplet made for the measurements of
`docs/work/hosting-fitness-runs-2026-11-27.md`: DigitalOcean Regular, 4 vCPU (shown as `DO-Regular`, VT-x exposed
to the guest), 8GB, no swap, Ubuntu 24.04.5, kernel 6.8.0-149-generic, systemd 255.4-1ubuntu8.18, in SFO3. It was
reached from the droplet the sessions run on, over the private network at 10.124.0.3, as root with the key
`~/.ssh/measure-droplet` made for it on 2026-11-27. The peer address 172.17.0.1 is on the dummy interface `hf0`
that measurement 12 used. Nothing else ran on the droplet but its agents.

The build was `f4f9818`, the head of `release-0.11.0`, built from a clean worktree as `harness.py build` builds:

```
CGO_ENABLED=0 go build -tags ts_debug_websockets -ldflags "-s -w" -o cogmer ./cmd/cogmer
```

with Go 1.27.3. Its sha256 was `bc6e0b9ec1b54e5f82b44e9a17efd9ed337b9b5584393201921aabb7f2af4669`.

The runs used a copy of `docs/work/hosting-fitness/harness.py`, `/srv/hf/harness_iso.py` on the droplet, with
these changes:

- `HF_ISO` picks how each daemon runs: `bare`, a process; `systemd`, a transient service; `gvisor`, a runsc sandbox
  on the platform `HF_PLATFORM` names.
- The harness runs as root. In every mode daemon i runs as the system user `hfNN`, made with `useradd --system
  --user-group --no-create-home --shell /usr/sbin/nologin`, and the harness runs that daemon's commands (`whoami`,
  `pair`, `create`, `invite`, `join`, `hook prompt`, `hook stop`) as the same user through `setpriv --reuid --regid
  --clear-groups`. Each daemon's `COGMER_HOME` is owned by its user, mode 0700, and its `HOME` is set to it.
- CPU, resident memory and PSS are summed over the processes of a sandbox. An address space shared by several
  processes counts once, found with `kcmp(KCMP_VM)`, since systrap's stub processes share one and each reports the
  whole of its PSS. CPU counts each process's reaped children.
- For the systemd and gVisor modes the sampler also reads `memory.current` and the `anon`, `file` and `shmem` lines
  of `memory.stat` from the service's or the sandbox's cgroup every 60 seconds.

Every fleet was made in the bare mode and copied fresh for each run, so every mode started from the same state.
`/srv/hf/drive.sh` and `/srv/hf/drive2.sh` ran the runs in order, and `/srv/hf/check.py` checked each before the
next started: every daemon alive, every turn delivered, the final turn in every room delivered, and the bare
daemon's figures of the size measurements 12 and 13 found. The results are in `/srv/hf/runs/` on the droplet.

| run | from (UTC) | daemons | warm, sample |
|---|---|---|---|
| baseline | 21:07 | none | 0s, 290s |
| bare, fixed | 21:12 | 4, identities and no rooms | 120s, 470s |
| bare, turns | 21:23 | 20, five groups of four, a turn a minute in each room | 120s, 470s |
| systemd, fixed | 21:34 | as bare, fixed | 120s, 470s |
| systemd, turns | 21:45 | as bare, turns | 120s, 470s |
| bare, starts | 21:56 | 4, the two-day stores of measurement 10, 6 starts | |
| systemd, starts | 22:06 | the same, from a fresh copy | |
| bare, fixed | 22:28 | 20, identities and no rooms | 120s, 470s |
| systemd, fixed | 22:39 | the same | 120s, 470s |
| gVisor systrap, fixed | 22:50 | 4 | 60s, 230s |
| gVisor KVM, fixed | 22:55 | 4 | 60s, 230s |
| gVisor systrap, fixed | 23:01 | 20 | 60s, 230s |

The baseline box was 0.5% busy, and steal was under 1.3% in every run. A first run of the bare daemons at N = 20 with
no rooms, at 22:16, was stopped by its check, which expected the PSS of N = 4. Its daemons' resident memory was that
of N = 4, 29.8MB against 29.6MB, and its PSS was lower, 7.15MB, because twenty processes share the program's pages.
The check was changed to test resident memory, and the run was made again at 22:28. The figures below are from the
second run.

## The systemd sandbox

Each daemon was started by:

```
systemd-run --quiet --collect --unit hf-uNN \
  -p User=hfNN -p Group=hfNN -p ReadWritePaths=<its COGMER_HOME> \
  -p StandardOutput=append:<its COGMER_HOME>/daemon.log -p StandardError=append:<its COGMER_HOME>/daemon.log \
  -p MemoryMax=512M -p PrivateTmp=yes -p ProtectSystem=strict -p ProtectProc=invisible \
  -p NoNewPrivileges=yes -p SystemCallFilter=@system-service \
  --setenv=COGMER_HOME=... --setenv=COGMER_ADDR=... --setenv=COGMER_PEER_ADDR=... \
  --setenv=COGMER_HOST=claude --setenv=COGMER_PREFLIGHT=off --setenv=COGMER_TAILCAT=off --setenv=HOME=... \
  /srv/hf/runs/<run>/cogmer daemon
```

and stopped by `systemctl stop hf-uNN`. The system call filter used systemd's default action, which kills the
process on a call outside the set. No service was killed, and the journal holds no seccomp or SIGSYS line for the
runs. Every option applied, and none stopped the daemon from working. On a running daemon, `systemctl show`
listed every property; `/proc/<pid>/status` showed the user's uid, `NoNewPrivs: 1`, `Seccomp: 2` and three
filters; in the service's mount namespace, as its user, `/tmp` was empty, `/proc` held only the processes of that
namespace, writing to `/etc` or `/srv/hf` failed with "Read-only file system", and another daemon's
`COGMER_HOME` could not be opened. The daemon paired, formed rooms, delivered every turn and started from stopped
with every option in force.

The figures for a daemon are the mean over the daemons. The box's CPU for each user is the box's CPU less the
baseline's and the harness's own, divided by the users.

| run | daemon CPU s an hour | box CPU s an hour for each user | PSS | resident | the service's cgroup | delivery, median and 95th percentile |
|---|---|---|---|---|---|---|
| bare, fixed, N = 4 | 4.63 | 11.9 | 11.85MB | 29.6MB | | |
| systemd, fixed, N = 4 | 4.15 | 2.8 | 11.91MB | 29.5MB | 6.4MB, 5.8MB anon | |
| bare, fixed, N = 20 | 4.08 | 3.3 | 7.10MB | 29.6MB | | |
| systemd, fixed, N = 20 | 3.88 | 2.8 | 7.09MB | 29.6MB | 6.3MB, 5.8MB anon | |
| bare, turns, N = 20 | 25.41 | 27.6 | 12.45MB | 37.2MB | | 0.004s, 0.011s, 240 of 240 |
| systemd, turns, N = 20 | 27.67 | 31.0 | 12.48MB | | 13.3MB, 11.0MB anon, 1.6MB file | 0.004s, 0.011s, 240 of 240 |

The final turn in every room was delivered in every run with turns, at most in 0.33s bare and 0.23s in the sandbox.
A daemon with turns wrote 23.1MB an hour to disk bare and 23.3MB in the sandbox.

The box's CPU for each user at the fixed load is a few seconds an hour against a baseline taken once, so its
differences between runs are noise. The daemon's CPU between the three windows of one run differed by up to 36%
bare and 61% in the sandbox with turns, and the median daemon by 25% and 45%, so the sandbox's 9% more daemon CPU
with turns is inside the spread of one run. The cgroup's memory is below the PSS at the fixed load because the
program's pages were most likely first read by the bare runs, and are charged to the cgroup that read them.

Six starts from stopped, as measurement 13 makes them (`harness.py wake --as-left --times 6`), on fresh copies of
the stores measurement 10 left at `/home/measure/runs/m10c/fill4`, two days of the reference user's turns:

| | bare, median (least, most) | systemd, median (least, most) |
|---|---|---|
| until the daemon answered at `/healthz` | 0.134s (0.074s, 0.150s) | 0.169s (0.160s, 0.252s) |
| until its peer port listened | 0.142s (0.074s, 0.175s) | 0.169s (0.160s, 0.252s) |
| until the turn written while it was stopped was in its store | 2.01s (0.98s, 2.26s) | 1.89s (1.17s, 2.39s) |
| until a turn it wrote reached the colleague | 1.00s (0.78s, 1.26s) | 1.07s (0.73s, 2.00s) |
| PSS a minute after the start | 79.1MB (42.8MB, 83.9MB) | 76.9MB (44.7MB, 81.9MB) |
| disk while stopped | 68.8MB | 68.8MB |

A start in the sandbox includes `systemd-run` making the unit, which adds about 0.035s at the median. The service's
cgroup held 40.6MB to 78.2MB a minute after each start, nearly all of it anon. Measurement 13 found 0.112s until
`/healthz` and 1.88s until the missed turn on the build `36162d5`.

## gVisor

gVisor was release-20261123.1 (`runsc --version`, OCI spec 1.2.1), from
`https://storage.googleapis.com/gvisor/releases/release/latest/x86_64/gvisor.tar.zstd`, whose sha512 matched
`gvisor.tar.zstd.sha512` from the same place, as gVisor's install page gives it. It was unpacked into
`/home/measure/gvisor/bin`.

`/dev/kvm` exists inside the droplet, and the CPU flags include `vmx`, so DigitalOcean exposes nested
virtualization on this size. `runsc --platform=<p> --network=host do` ran a shell under `kvm`, `systrap` and `ptrace`.
`dd if=/dev/zero of=/dev/null bs=1 count=300000`, about 600,000 system calls, took:

| where | time |
|---|---|
| the host | 0.44s |
| gVisor, KVM | 0.68s |
| gVisor, systrap | 3.46s |
| gVisor, ptrace | 17.0s |

Each daemon ran in a sandbox of its own, started by `runsc --root /run/hf-runsc --platform <p> --network=host run
--bundle <dir> <id>`, from an OCI bundle written for it: an empty root, `/proc`, a tmpfs at `/tmp`, the host's `/etc`
read-only, the program read-only and the daemon's `COGMER_HOME` read and written, each at its host path; the
user's uid and gid; `noNewPrivileges`; namespaces for pid, ipc, uts and mount; and the cgroup `/hf/<id>`. It was
stopped by `runsc kill <id> TERM` and `runsc delete --force <id>`. A sandbox is five processes or more: `runsc run`,
which a detached start or a containerd shim would replace, the sentry (`runsc-sandbox`), the gofer, a parking
process, and under systrap stub processes that share one address space.

| run | daemon CPU s an hour | box CPU s an hour for each user | PSS | of it, `runsc run` | the sandbox's cgroup |
|---|---|---|---|---|---|
| bare, fixed, N = 4 | 4.63 | 11.9 | 11.85MB | | |
| gVisor systrap, fixed, N = 4 | 21.05 | 25.5 | 31.12MB | 3.31MB | 16.9MB: 7.5MB anon, 7.6MB shmem |
| gVisor KVM, fixed, N = 4 | 16.16 | 22.5 | 32.34MB | 3.41MB | 33.6MB: 7.8MB anon, 7.5MB shmem |
| bare, fixed, N = 20 | 4.08 | 3.3 | 7.10MB | | |
| gVisor systrap, fixed, N = 20 | 16.81 | 19.5 | 19.44MB | 2.26MB | 16.9MB: 7.6MB anon, 7.6MB shmem |

Each run was valid. A sandbox with no rooms cost 19MB to 20MB of PSS more than a bare daemon at N = 4 and 12.3MB more
at N = 20, of which 2MB to 3MB is the `runsc run` process. `MemAvailable` at the start of the run at N = 20 was 395MB
below the baseline, 19.8MB for each user. The shmem in the sandbox's cgroup is the daemon's own memory, which the
sentry holds in a file of its own. A sandbox took 12 to 17 CPU seconds an hour more than a bare daemon with no rooms,
which with no rooms comes from the loops a daemon runs with no colleagues. These runs sampled 230s, and the daemon's CPU between windows
differed by up to 58%.

A pilot at 20:57, a group of four with turns under systrap for 90s, before the full runs, delivered 9 of 9 turns at a
median of 0.109s against 0.003s bare, and its sandboxes took 85 CPU seconds an hour against 29 bare. It is too short
to stand as a measurement.

`--network=host` gives the sandbox the host's network stack, so a socket call goes to the host's kernel. gVisor's own
network stack, netstack, which a sandbox meant to keep the host's kernel out of reach would use, runs TCP inside the
sentry and needs a network namespace and a link for each sandbox. These figures therefore understate what gVisor
costs a hosted user in memory, in CPU and in the delivery of a turn.

## What the runs do not show

- gVisor at the measurement 12 load with turns, beyond the 90s pilot, and gVisor on stores of two days. Starts from
  stopped under gVisor were not timed.
- gVisor with netstack, or started detached or by containerd.
- Whether KVM is exposed on other droplet sizes, on other providers, or on servers rented for hosting.
- The sandbox's `MemoryMax` reached. No daemon came near 512MB.
- Each run was made once, and every daemon ran on the one box, with the overlay off.
