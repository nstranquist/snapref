.PHONY: init verify verify-release test test-live race vet build cross release-check release-repro release-dist \
	public-hygiene content-gate claims-fresh public-gate

init:
	GOWORK=off go run -mod=readonly ./cmd/snapref runtime install --runtime chrome-for-testing --channel stable
	GOWORK=off go run -mod=readonly ./cmd/snapref runtime install --runtime headless-shell --channel stable

verify: test race vet build cross release-check

verify-release: verify release-repro public-gate

test:
	GOWORK=off go test -mod=readonly -short ./...

test-live:
	GOWORK=off go test -mod=readonly ./...

race:
	GOWORK=off go test -mod=readonly -race -short ./...

vet:
	GOWORK=off go vet -mod=readonly ./...

build:
	GOWORK=off go test -mod=readonly -run '^$$' ./cmd/snapref

cross:
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 GOWORK=off go test -mod=readonly -run '^$$' -exec=true ./...

release-check:
	GOWORK=off go test -mod=readonly -run '^TestRelease' ./...

release-repro:
	GOWORK=off go run -mod=readonly ./cmd/snapref-release --verify-repro

release-dist: release-check release-repro
	GOWORK=off go run -mod=readonly ./cmd/snapref-release --out dist

# Public-text gate. This repository is public; run public-gate before every
# push, tag or release.
#   public-hygiene  private-name scan of the tree of HEAD and of the history
#                   since the previous tag (scripts/public-hygiene-scan). The
#                   patterns are private: they come from
#                   NICOS_PUBLIC_CHECK_PATTERNS or
#                   ~/.nicos-dev/public-repo-check/patterns.txt.
#   content-gate    every claim in tracked Markdown is registered in
#                   docs/claims.json. release-check runs it too.
#   claims-fresh    no registered claim is past its check-again date, and the
#                   tag behind each release claim exists.
public-hygiene:
	perl scripts/public-hygiene-scan release

content-gate:
	GOWORK=off go run -mod=readonly ./cmd/snapref-content-gate check

claims-fresh:
	GOWORK=off go run -mod=readonly ./cmd/snapref-content-gate fresh

public-gate: public-hygiene content-gate claims-fresh
