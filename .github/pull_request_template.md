## What and why

<!-- The problem this fixes, and what the change does about it. -->

## Checklist

- [ ] `go build`, `go vet ./...` and `go test ./...` pass
- [ ] Generated files are current (`go run . -s` leaves `git status` clean)
- [ ] `docs/CHANGELOG.md` has a line under Unreleased
- [ ] `docs/UPGRADING.md` has a line if behaviour or config changed
- [ ] A change to a workflow updates `.github/workflows/actions.lock` in the same
      pull request (run `gh actions-lock`; never edit the file by hand)
- [ ] No secrets, tokens or real captured messages in the diff
