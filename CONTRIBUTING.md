# Contributing

Issues and pull requests are welcome.

- Keep to the standard library; railyard has no dependencies and should stay
  that way.
- Run `go test ./...` and `golangci-lint run` before opening a pull request.
  CI also runs the tests with `-race`; the scheduler is concurrent, so please
  run that locally if you can.
- Scheduler behaviour is tested with a fake runner in `internal/sched`; a new
  rule (overlap, retry, follow) needs a test there.
- Cron parsing lives in `internal/cron`. Add a case to the `TestNext` table
  for anything you change, including daylight-saving edges.
- The panel is plain HTML, CSS and JavaScript under `internal/server/ui`.
  The content security policy forbids inline scripts and styles, so set
  colours and sizes through `data-*` attributes and the CSSOM.
- Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/).
