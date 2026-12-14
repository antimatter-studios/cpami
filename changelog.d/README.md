# changelog.d

Changes that have not been released yet, one file per pull request. A release
gathers them into a dated section of [`CHANGELOG.md`](../CHANGELOG.md) and
deletes them, so this directory holds only what the next release will say.

A fragment is named for its branch — `fix/run-end-bound` writes
`fix-run-end-bound.md` — and holds one or more level-3 headings, each over
`- ` entries:

```markdown
### Fixed

- **The run-end bound is checked.** A run that ends past the device is
  refused rather than read.
```

Keep a Changelog's headings (`Added`, `Changed`, `Deprecated`, `Removed`,
`Fixed`, `Security`) come first in the release, in that order; any other
heading follows in the order the fragments first use it. Fragments are read in
file-name order, so two machines gather the same section.

Never edit `CHANGELOG.md` for an unreleased change: two pull requests doing
that conflict over the same lines at the top of one file, which is the whole
reason this directory exists. `scripts/changelog-check.sh` (run by `chore lint`
or by hand) refuses a fragment that is malformed and a `CHANGELOG.md` that
carries unreleased entries of its own; `scripts/changelog-gather.sh VERSION`
is what a release run calls before the tag.
