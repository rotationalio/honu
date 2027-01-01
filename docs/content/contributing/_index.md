---
title: Contributing
description: How to contribute code and documentation, for people and AI agents.
weight: 450
---

HonuDB is an open source project that is supported by a community who will gratefully accept any contributions you might make to the project. Large or small, any contribution makes a difference! While Rotational Labs funds the development of HonuDB, we have committed to ensuring that HonuDB always remains open source; please rest assured that your contributions build the community and is not simply free work.

Database development is notoriously difficult -- but hopefully contributing to database code is not. For example, the implementation of an algorithm or component can often be accomplished without affecting the rest of the database code. If you're not sure where to start, look for `TODO` comments in the code or [get in touch with us](https://rotational.io/contact)!

Beyond the code, there are many ways to contribute:

- Submit a feature request or bug report on our [GitHub Issues](https://github.com/rotationalio/honu/issues).
- Add to the documentation or help us with our website, [honudb.dev](https://honudb.dev).
- Write a blog post, tweet, or share our project with others.
- Star our [GitHub repository](https://github.com/rotationalio/honu)!
- Translate our documentation into another language.
- Write unit or integration tests for Honu.
- Tell us about how you're using HonuDB!

There are lots of ways to get involved, and we'd love to have you be a part of our community.

## The ecosystem

| Repository | Holds | Developer setup |
| ---------- | ----- | --------------- |
| [rotationalio/honu](https://github.com/rotationalio/honu) | The database, the Go client, and this documentation | [README](https://github.com/rotationalio/honu#readme) |
| [rotationalio/pyhonu](https://github.com/rotationalio/pyhonu) | The Python client | [README](https://github.com/rotationalio/pyhonu#readme) |
| [rotationalio/helm-charts](https://github.com/rotationalio/helm-charts) | The Helm chart for Kubernetes | [README](https://github.com/rotationalio/helm-charts#readme) |

The Go client defines how a client behaves, and the Python client matches it.

## Documentation

Documentation for users is on this site, which covers every repository above. Its pages are Markdown files in `docs/content/` of the `honu` repository, and it is built with [Hugo](https://gohugo.io/) and published from the `main` branch. Documentation for developers, such as how to set up and test a repository, belongs in that repository's `README.md`.

To preview the site, install Hugo and Go, then run:

```bash
cd docs
hugo server
```

When you change how HonuDB or a client behaves:

1. Update the pages that describe it. A change in `pyhonu` or `helm-charts` needs a pull request to `honu` too.
2. Run the commands and code on the pages you changed against a released image.
3. Check the spelling with `cspell`, and check that the site builds without warnings:

```bash
cd docs
hugo --gc --minify --panicOnWarning --renderToMemory
```

A new top-level section appears in the [table of contents](/quickstart/#documentation) by itself. Give its `_index.md` a `description`.

## Instructions for AI agents

Before you change anything, read the `AGENTS.md` file at the root of each repository that you work in, and follow it:

- [honu/AGENTS.md](https://github.com/rotationalio/honu/blob/main/AGENTS.md)
- [pyhonu/AGENTS.md](https://github.com/rotationalio/pyhonu/blob/main/AGENTS.md)
- [helm-charts/AGENTS.md](https://github.com/rotationalio/helm-charts/blob/main/AGENTS.md)

The [documentation](#documentation) steps above apply to you as well. A change that affects users is not finished until this site describes it.
