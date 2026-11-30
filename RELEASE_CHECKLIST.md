# Release checklist

Public source is at https://github.com/nstranquist/snapref. The current
tag is `v0.3.2` (2026-11-30). Complete the remaining items before a signed 1.0.

- [x] Clear the public name and module path with the repository owner. Public name is SnapRef; module path is `github.com/nstranquist/snapref`.
- [x] Run `make verify-release` from a clean standalone checkout.
- [x] Run `make public-gate` before each push or tag. It scans the release
  tree and the history since the previous tag for private names, checks that
  the claims in the Markdown files are registered in `docs/claims.json`, and
  checks their check-again dates.
- [x] Run `gitleaks git . --redact=100 --no-banner` and resolve every finding.
- [x] Confirm that `EXTRACTION.json` matches the reviewed factory source.
- [x] Run `snapref self-test` with the selected managed runtime.
- [ ] Pass the physical Windows and Chrome gate. Wine evidence is not enough.
- [x] Remove the sibling ProcessTree `replace`. ProcessTree `v0.1.0-rc.1` is
  vendored at `processtree/` (reviewed MIT copy). A later change may switch
  to a published ProcessTree SemVer once that module has a remote.
- [x] Review the dependency graph with `go list -m -json all` and confirm
  every compiled module is indexed under `third_party/licenses/`.
- [x] Review `NOTICE`, `THIRD_PARTY_NOTICES.md`, every bundled license text,
  and the managed-browser terms.
- [x] Confirm that `VERSION`, `package.json`, the CLI version, the intended tag,
  and `CHANGELOG.md` agree (`0.3.2` / tag `v0.3.2`).
- [x] Verify every entry in `SHA256SUMS` against the final archives (done for
  `v0.2.0-rc.2`; the tags after it have no published archives yet).
- [x] Keep Nicos adapters and control-plane code outside this repository.
- [x] Obtain explicit approval before you create a remote, push, tag, or
  publish. Public repo, unsigned tags `v0.2.0-rc.1` through `v0.3.2`, and
  unsigned GitHub prereleases for `v0.2.0-rc.1` and `v0.2.0-rc.2` exist. The
  tags from `v0.2.0` on have no GitHub release page. GPG-signed artifacts do
  not.
