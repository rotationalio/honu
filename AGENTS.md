# Project Overview & Stack

The Honu Database is an eventually consistent replicated document database that is
intended for large systems that are distributed globally. Honu uses bandit based
anti-entropy replication to quickly replicate collections across multiple nodes.

- Language: Go 1.27+ (see `go.mod` for exact toolchain)
- Architecture: Go HTTP service with binary built in `cmd/` and common code in `pkg/`
- User documentation is a Hugo website in `docs/`
- Honu is in beta: until v1.0.0, breaking API and on-disk changes need no
  compatibility shims or version bumps.

## Commands

- Test all: `go test -race ./...`
- Lint & format: `staticcheck ./...`, `go vet ./...`, and `gofmt -s -w .`
- Modernize: run `go fix ./...` after changing Go code, to keep the `gopls` analyzers
  quiet; afterwards `go fix -diff ./...` should print nothing.
- Code generation: `go generate ./...` (msgp, installed with
  `go install github.com/tinylib/msgp@latest`). Run it after changing a struct with
  `msg` tags and commit the generated files; afterwards the tree should have no diff.
- Tidy modules: `go mod tidy`
- Spellcheck: `cspell`, or `npx cspell <files>` to check only the files you changed
  (a full run reports words that are already in the repository).
- Hugo build (run from `docs/`): `cd docs && hugo --gc --minify --panicOnWarning --renderToMemory`
- Golden vectors: `go run ./cmd/golden` (add `-format lani` to write one format)

## Go Conventions

- Always pass `context.Context` as the first parameter in I/O or network functions.
- Use `any` instead of `interface{}`.
- Call the replica that the code runs in the local replica (`local` in identifiers),
  not "self" or "this replica". Call the replicas that it connects to, or that connect
  to it, peers, remote replicas, or `remote`.
- Check errors by assigning in the `if` statement rather than with `:=` on the line
  before it. Declare the variables first (with `var`, or as named results), then
  assign them in the condition:

  ```go
  var idx *metadata.Index
  if idx, err = c.Index(identifier); err != nil {
  	return err
  }
  ```
- Changing a type that is encoded on the wire or on disk (in `pkg/api/v1` or
  `pkg/metadata`) requires updating the specs in `docs/content/architecture/lani/` and
  `docs/content/architecture/msgpack/`, and the golden vectors in `pkg/lani/golden` and
  `pkg/msgpack/golden` (then regenerate the archives).
- msgpack omits the fields that JSON omits. msgp's `omitempty` only omits a nil slice,
  so give a slice field a named type with an `IsZero` method and tag it `omitzero`.
- Update this file when project conventions change.

### Errors

- Import `go.rtnl.ai/honu/pkg/errors` as `errors`; it re-exports `New`, `Fmt`, `Is`,
  `As`, and `Join`, so do not import the standard library `errors` alongside it.
- Do not use `errors.New` inside of functions. Define errors as variables instead:
  errors that reach API clients are `errors.Status(code, message)` variables in
  `pkg/errors/errors.go`, and errors internal to a package go in that package's
  `errors.go` file. Wrapping a defined error with `errors.Fmt("%w: ...", ErrX)` inside
  a function is fine; the status is found with `errors.As` through any wrapping.
- Types that the API accepts implement `Validate() error`, which returns
  `errors.ValidationErrors` built with `errors.ValidationError` from field errors such
  as `errors.MissingField` and `errors.InvalidField`, so that every invalid field is
  reported in one 400 reply.
- HTTP handlers return errors rather than writing them; the server renders status
  errors and logs any other error as a generic 500, so internal details never reach
  the client.

## Testing Rules

- Find the CI plan in the .github/workflows folder.
- Co-locate unit tests (`*_test.go`) next to implementation files.
- Tests in `pkg/server` and its subpackages are white-box: they use the package under
  test (no `_test` packages and no `_internal_test.go` files).
- Prefer table-driven tests using `t.Run` subtests.
- Add a regression test for every bug fix when practical.
- Use "github.com/stretchr/testify/require" for assertion statements in tests
- Every require assertion must have a message explaining why the assertion is needed
  or what the assertion is testing for.

## Version Bumps

The version is set by the constants in `pkg/version.go`. A version such as
`v0.9.1-beta.1` has two forms:

- `0.9.1-beta.1` is the full version, reported by `/v1/status`, the logs, and the Go
  client. `honudb --version` prints only `0.9.1`.
- `v0.9.1` is the git tag. Tags leave out the release level and number, so the image
  tags, release archives, and Go module version do too.

The maintainer commits a version bump directly to `main`: do not open a branch or a
pull request for it.

1. Set `VersionMajor`, `VersionMinor`, `VersionPatch`, `VersionReleaseLevel`, and
   `VersionReleaseNumber` in `pkg/version.go`.
2. Update the pinned versions in `docs/` (image tags, release download URLs and file
   names, `go install` and `go get` versions) and the example version in
   `pkg/client/client.go`. Find them with the previous version, for example
   `git grep -n "0\.9\.0"`.
3. If the release level changed, update the wording everywhere it appears: the home
   page badge, the callouts and text in `docs/content/`, and this file. Find it with
   `git grep -niwE "alpha|beta"`.
4. Leave versions in test data and golden vectors as they are; they are fixtures.
5. Update the Helm chart version in `docs/content/deployment/kubernetes.md` only once
   that chart is published at https://helm.rotational.dev.
6. Tell the maintainer what has to change in other repositories: the chart `version`
   and `appVersion` in `rotationalio/helm-charts`, and the default `HONU_VERSION` in
   `docker-compose.yaml` of `rotationalio/pyhonu`.

The documentation is published when `main` is pushed, but the image and archives that
it names exist only after the tag is pushed. Push the tag right after the commit, wait
for the Containers and Releases workflows, then run the commands in the documentation
against the new release.

## Documentation

- Use `cspell` to ensure spelling is correct; maintain the `cspell.json` file for
  correct spellings of words or variable names that `cspell` does not recognize.
- Lists in `cspell.json` should be ordered alphabetically.
- Use the `readable-prose` skill for creating documentation.
- User documentation should be added to the Hugo site in `docs/`
- Read `docs/DESIGN.md` before changing the website's styles or colors, and update it
  when they change.
- Developer documentation with general instructions, information, and setup should be
  placed in `README.md`, deeper information such as architecture descriptions,
  requirements and decisions, etc. should be added to the Hugo site in `docs/`
- Web links to the repository use `https://github.com/rotationalio/honu`;
  `go.rtnl.ai/honu` is only the Go module path.

# PR Instructions

- We use Shortcut for project management; Shortcut stories are referred to as SC-XXXX
  where XXXX is the story number.
- If working on a Shortcut story make sure the branch is sc-XXXX/feature where XXXX is
  the story number and feature is a slugified short description of the feature.
- If working on a Shortcut story add "FIXES SC-XXXX" to the body of the git commit
  message.
- When working on a story, make sure it is added to the current sprint, assigned an
  owner if not already assigned, and moved to the "Working on it" state.
- Ensure all stories being worked on have an effort estimate of 1, 2, 3, 5, or 8 points.
- Start commit subjects and PR titles with a bracket prefix for the type of change:
  [FEAT] for features, [FIX] for bug fixes, or [CHORE], [DOCS], [STYLE],
  [REFACTOR], [PERF], or [TEST] where appropriate. This is not the `feat:` style of
  conventional commits.
- Fill PR descriptions from `.github/pull_request_template.md`.
- Always run `staticcheck ./...` and `go test -race ./...` before committing.

### Git and attribution

- Don't stage or commit anything unless I explicitly ask you to. Saying "next step",
  or running a skill whose purpose is to commit, counts as asking.
- Never add attribution to commits, pull requests, or drafted text. That means no
  "Generated with ..." footers and no Co-Authored-By trailers.
- Never commit secrets such as `.env` files or local `*.db` databases.
- All git commits must be signed; prompt the user to unlock the gpg agent if needed.

# Improve these instructions

Suggest improvements only when a task reveals a concrete, reusable gap or conflict.
Explain the proposed change and ask before editing unless already requested. Otherwise
stay silent: do not announce "no improvements," invent suggestions, or repeat guidance
already captured here. Keep this general so that any local or remote agent can use it
as a reference, no matter the provider.
