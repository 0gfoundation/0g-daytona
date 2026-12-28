# Changelog

What changes in 0G's runtime from version to version, newest first. A change is
written here in the pull request that brings it, and the heading loses `(unreleased)`
when the version is tagged.

The runtime began as a fork of Daytona v0.189.0. Since v1.0.0 it has version numbers
of its own; before that a version had Daytona's number and a count of ours.

## v1.0.0 (unreleased)

A sandbox keeps its files through a restart of the machine, and one in `error` can be started again.

Released together with AgentDNA 0.7.0 and version 0.4.0 of the sandbox provider:
[0g-sandbox#190](https://github.com/0gfoundation/0g-sandbox/pull/190),
[0g-agentic-id#339](https://github.com/0gfoundation/0g-agentic-id/pull/339) and
[0g-agentic-id#331](https://github.com/0gfoundation/0g-agentic-id/pull/331).

- A sandbox whose container stopped by itself, as all of them do when the machine
  restarts, gets a new backup before it is archived. What it wrote last is no
  longer lost (#27).
- A sandbox in `error` can be started again: from its container, or from its backup
  when there is no container. Until now it could only be deleted (#27).
- A start that waits, for its runner or for the registry, can be stopped and deleted
  (#27).
- The runner takes up the jobs it had not finished once the API answers, and reports
  a result until the API has taken it. No job goes to a runner that has gone while it
  waited for one. An interrupted job no longer blocks its sandbox (#27).
- A start that fails leaves nothing running (#27).
- `BLOCKED_EGRESS_CIDRS` on the runner: the networks no sandbox may open a connection
  to. The runner sets the rules itself, before its first job and after every restart,
  puts back what others change, closes its own ports to the sandboxes too, and does not
  start when it cannot. Unset, nothing changes (#27).
- A request reaches a sandbox with the caller's own headers only, and a redirect a
  sandbox answers with goes back to the caller. An upload that asks first
  (`Expect: 100-continue`, as curl does with a large file) is no longer refused (#27).
- A runner that died is back within seconds (#27).
- A sandbox's backup image goes from the machine together with its container. What
  older versions left behind is removed once a day: `BACKUP_IMAGE_SWEEP_INTERVAL`,
  24h unless set, 0 = off. A backup that meets a read-only or restarting registry
  waits up to 15 minutes instead of failing (#26).
- `SNAPSHOT_DEACTIVATION_ENABLED=false` keeps unused snapshots active, `DEFAULT_SNAPSHOT`
  may be empty, and a system admin may delete a general snapshot (#20).

**What to do**

1. Before the update, stop and archive every running sandbox and wait until each one
   says `archived`: the version before can still lose what was written last.
2. Update the sandbox provider (0g-sandbox 0.4.0) first or at the same time, then the
   API and the runner. These two may run in different versions for a while. There is no
   database migration.
3. `SNAPSHOT_DEACTIVATION_ENABLED` is unset, `true` or `false`. Any other value stops the
   API at its start.
4. With `BLOCKED_EGRESS_CIDRS` set on the runner, a container of your own that keeps such
   rules in the runner's network can go. Name every network the sandboxes are to stay out
   of, the machine's own address too when it is a public one. Sandboxes that are linked
   with each other do not reach each other while `172.16.0.0/12` is on the list. Set
   `INTER_SANDBOX_NETWORK_ENABLED=false` beside it: neighbours on one bridge are kept
   apart by that.
5. Where sandboxes ran with the Daytona daemon, that is without
   `USE_SNAPSHOT_ENTRYPOINT=true`: once the API and the runner both run this version, give
   the API's admin key and the runner's key new values.

## v0.189.0-0g.3 (2026-11-25)

Runner only.

- Each sandbox's use on `/metrics`: CPU, memory, tasks, network and disk. A limit on
  tasks for each sandbox, `SANDBOX_PIDS_LIMIT`, 4096 unless set (#17).
- Each sandbox reads its own limits and use in `/run/0g/environment.json` (#18), and
  there also what the provider is about to do to it (#19).

## v0.189.0-0g.2 (2026-10-30)

Runner only.

- Sandboxes no longer run privileged (#16).
- `USE_SNAPSHOT_ENTRYPOINT=true`: a sandbox runs its image's own entrypoint, without
  the Daytona daemon (#16).

## v0.189.0-0g.1 (2026-07-08)

API and proxy.

- `publicPorts`: a public sandbox shows only the ports on its list; every other port
  asks for the owner's access. This version migrates the database.
