# Verification

The optional `tools/verify` package runs a fixed suite of caller-approved
checks. It can be used directly, registered as a model tool, and attached
as a required final gate. None of these options is enabled implicitly.

```go
suite, err := verify.New(verify.Config{Checks: []verify.Check{
    {
        Name: "lint",
        Run: func(ctx context.Context) (verify.Outcome, error) {
            // Call an existing trusted lint/check service.
            passed, err := runLint(ctx)
            return verify.Outcome{Passed: passed}, err
        },
    },
}})
if err != nil {
    return err
}
tool, err := suite.Tool()
if err != nil {
    return err
}
a, err := agent.New(agent.Config{
    Model: model,
    Tools: []agent.Tool{tool},
    FinalVerifier: suite,
})
// Check err before calling a.Run.
```

The model can invoke verify_project with an empty object only. It cannot
choose a command, path, environment, or arguments. The tool result contains
a report, complete flag and passed flag. Only passed=true is success; a
failed check is a structured observation, not a transport failure. The
model may use it to decide on a correction in the existing bounded loop.

When FinalVerifier is set, the runtime invokes it once after a valid final
model response, even for text-only turns. It returns success only if all
checks passed and the verifier completed without error. The report is
retained in Result.Verification when valid. CheckFailed and other non-pass
statuses produce ErrVerificationFailed; backend errors produce
ErrVerificationUnavailable; malformed evidence produces
ErrInvalidVerification. Parent cancellation remains a context error.
A final-gate failure does not undo tool effects or trigger automatic
model retries; Result.Text and history are diagnostic, not proof of success.

## Run trusted existing commands

```go
check, err := verify.Command(verify.CommandConfig{
    Executable: absoluteGoExecutable,
    Dir: absoluteProjectDirectory,
    Args: []string{"test", "./..."},
    Env: approvedEnvironment,
})
// Check err, then register check as a verify.Check.Run.
```

The command adapter uses os/exec directly, without shell construction or
PATH lookup. Executable and working directory must be absolute. Arguments
and the explicit environment are copied at configuration time; platform
requirements (such as Windows SYSTEMROOT) may still be supplied by Go.
Stdin and raw stdout/stderr are not exposed to the model. Nonzero exit
status is recorded; start errors, signal termination and timeouts remain
distinct from a passed check. To surface diagnostics, use a caller-owned
check/tool with explicitly reviewed, bounded and redacted results.

**Verification is an execution capability, not a read-only operation.**
Tests, build hooks, linters and scripts can run arbitrary project code.
Authorize both the executable and the code it runs. If a project contains
untrusted or model-generated executable code, use a separately isolated
CI/container/backend through CheckFunc. The command adapter neither
sandboxes files/network nor guarantees termination of all descendants.
A context deadline is cooperative for callbacks; it does not abandon a
callback that ignores cancellation.

Suites have at most 16 checks, default per-check timeout 30 seconds
(maximum five minutes) and default overall timeout two minutes (maximum
ten minutes), including waiting for an earlier invocation. Checks execute
in order. Per-check failure or timeout does not skip later checks unless the
suite context is done; pending checks then remain not_run. Each suite
serializes its own invocations, not other workspace handles or processes.
The final report reflects observations at execution time, not a snapshot
seal or proof that external state cannot change.

Run the offline example: `go run ./examples/verification`.
