# Project Overview & Stack

The Honu Database is an eventually consistent replicated document database that intended 
for large systems that are distributed globally. Honu uses bandit based anti-entropy 
replication  to quickly replicate collections across multiple nodes.

- Language: Go 1.27+ (see `go.mod` for exact toolchain)
- Architecture: Go HTTP service with binary built in `cmd/` and common code in `pkg/`
- User documentation is a Hugo website in `docs/`

## Commands

- Test all: `go test -race ./...`
- Lint & format: `staticcheck ./...` and `gofmt -s -w .`
- Tidy modules: `go mod tidy`
- Spellcheck: `cspell`
- Hugo build: `hugo --gc --minify --panicOnWarning --renderToMemory`

## Go Conventions

- Always pass `context.Context` as the first parameter in I/O or network functions.
- Use `any` instead of `interface{}`.
- Do not use `errors.New` inside of functions, instead define errors as variables in an 
  `errors.go` file and return the variable.
- Check errors by assigning in the `if` statement rather than with `:=` on the line
  before it. Declare the variables first (with `var`, or as named results), then
  assign them in the condition:

  ```go
  var idx *metadata.Index
  if idx, err = c.Index(identifier); err != nil {
  	return err
  }
  ```
- Update this file when project conventions change.

## Testing Rules

- Find the CI plan in the .github/workflows folder.
- Co-locate unit tests (`*_test.go`) next to implementation files.
- Prefer table-driven tests using `t.Run` subtests.
- Add a regression test for every bug fix when practical.
- Use "github.com/stretchr/testify/require" for assertion statements in tests
- Every require assertion must have a message explaining why the assertion is needed 
  or what the assertion is testing for.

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

# PR Instructions

- We use Shortcut for project management, shortcut stores are referred to as SC-XXXX 
  where XXXX is the story number.
- If working on shortcut story make sure the branch is sc-XXXX/feature where XXXX is 
  the story number and feature is a slugified short description of the feature.
- If working on a shortcut story add "FIXES SC-XXXX" to the body of the git commit message.
- When working on a story, make sure it is added to the current sprint, assigned an 
  owner if not already assigned, and moved to the "Working on it". 
- Ensure all stories being worked on have an effort estimate of 1, 2, 3, 5, or 8 points.
- Use conventional commits to describe the type of change, prefix the PR title with 
  [FEAT] for features or [FIX] for bug fixes. You can also use the [CHORE], [DOCS], 
  [STYLE], [REFACTOR], [PERF], and [TEST] prefixes where appropriate.
- Always run `staticcheck ./...` and `go test -race ./...` before committing.

### Git and attribution

- Don't stage or commit anything unless I explicitly ask you to.
- Never add attribution to commits, pull requests, or drafted text. That means no 
  "Generated with ..." footers and no Co-Authored-By trailers.
- Never commit secrets such as `.env` files or local `*.db` databases.
- All git commits must be signed, prompt the user to unlock gpg agent if needed.

# Improve these instructions

Suggest improvements only when a task reveals a concrete, reusable gap or conflict. 
Explain the proposed change and ask before editing unless already requested. Otherwise 
stay silent: do not announce "no improvements," invent suggestions, or repeat guidance 
already captured here. Keep this general so that any local or remote agent can use it 
as a reference, no matter the provider.
