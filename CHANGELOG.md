# Changelog

What 0G's fork changes on top of Daytona v0.189.0, one section per version, newest
first. A change is written here in the pull request that brings it, and the heading
loses `(unreleased)` when the version is tagged.

## v0.189.0-0g.4 (unreleased)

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
  a result until the API has taken it. An interrupted job no longer blocks its
  sandbox (#27).
- A start that fails leaves nothing running (#27).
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
