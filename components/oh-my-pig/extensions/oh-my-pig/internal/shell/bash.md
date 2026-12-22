Persistent bash.
Each call starts in the session cwd.
Run finite commands directly (default deadline 300s). `timeout: 0` removes the deadline unless `tools.maxTimeout` caps it.
`notify` reports matching output lines once backgrounded; it does not background a call. Match only lines you'd act on: too many matches switch it off.
Don't trunc output by habit, result will be summarized and saved as an artifact.
Long-lived services:
- Use `name` for a supervised server, `ready` to await startup. No command `timeout`; pty defaults true.
- ready needs log regex or port (both if given); host defaults localhost, ready.timeout 30s.
- `notify` (regex) sends each matching output line as a follow-up while the service runs.
Non-`pty` commands still running after 60s (or 1s before the deadline, if sooner) return a job ID unless the job cap is full.
Need a job's outcome? Use `wait`, not `sleep; tail` or `while pgrep`. A build lock? Run the build; let it wait on the lock.
