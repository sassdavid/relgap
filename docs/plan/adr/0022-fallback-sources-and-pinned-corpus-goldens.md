# relgap ADR-0022: Fallback sources, and corpus goldens read at a fixed commit

- Status: accepted (2026-12-14). The owner chose both parts after the nightly live corpus failed
  from 2026-12-09 on (issue #160).
- Specs: [source-adapters.md](../specs/source-adapters.md) and [testing.md](../testing.md).

## Context
On 2026-12-08 anthropics/claude-code reworded a 2.1.319 bullet in `CHANGELOG.md` on its default
branch (commit 336c0d37). The v2.1.319 release body kept the words it was published with. relgap
drops a release-body bullet only when its normalized words equal a changelog bullet of the same
version, so the digest held both wordings. The bullet is below the default `--min-confidence`, and
`hidden` went from 427 to 428. The live corpus compares the claude-code digest with its golden
exactly, so every nightly run failed.

The duplicate shows up in user digests too. Over claude-code 2.0.0..2.1.330, 39 release-body
entries survived the merge. 16 belong to 2.1.146, which has no section in the changelog. 6 are
rewordings of a changelog bullet in the same version (2.1.69, 2.1.89, 2.1.110, 2.1.214, 2.1.277,
2.1.319), at a word overlap of 0.62 to 0.95. The other 17 are bullets the changelog doesn't have.

The golden itself depends on upstream content that changes. Upstream edited released sections of
`CHANGELOG.md` in 3 of its 51 commits from 2026-10-01 to 2026-12-14. The live test already ignores
`#L` line anchors, because the file grows above old entries, but any reworded bullet inside a
golden range changes the digest without a change in relgap.

Renovate reads a version's notes from one source: the changelog file, then the release body when
the file has no notes for that version (`addReleaseNotes` in
`lib/workers/repository/update/pr/changelog/release-notes.ts`, which calls `getReleaseNotesMd`
first and `getReleaseNotes` only when it returns nothing).

## Decision
- A registry source takes `fallback: true`. relgap fetches and reads such a source only for the
  versions that the sources before it gave no entries for. Sources without it merge as before.
- claude-code's `gh-release` source sets it. Its release bodies copy `CHANGELOG.md`, so they now
  fill only versions such as 2.1.146. The digest of 2.1.300..2.1.319 fetches no release body.
- A corpus tool in `testdata/corpus.yaml` takes `golden_ref`, a commit. The live test compares the
  golden with a digest whose registry entry reads every changelog-file source at that commit. It
  writes the entry to the `registry/` directory of a separate cache, where relgap loads updated
  entries ([ADR-0002](0002-override-registry-in-repo.md)). The adapters and breaking checks still
  digest the registry's own ref, so they see the current file.
- `TestSpec_source_adapters_2` writes the same entry with the `corpuspin` script command, so the
  cassette, the golden and the live comparison read the same commit. claude-code's golden_ref is
  0ed94698, the commit of tag v2.1.319.
- The live test writes the golden and live data without `#L` anchors, as it compares them, so the
  drift issue's diff shows only what counts. The diff in issue #160 was 2,300 lines of moved
  anchors around the one changed count.

## Alternatives rejected
- Fuzzy matching of release-body bullets against changelog bullets: the rewordings overlap at 0.62
  and up, but two different 2.1.42 bullets already overlap at 0.33, so any threshold is a guess,
  and it would change the merge of every tool.
- Dropping `gh-release` from claude-code: the digest would lose 2.1.146.
- Re-recording the golden whenever upstream edits a section: the golden would hold the duplicate,
  and the next edit inside the range would fail the nightly run again.
- Comparing only counts and kinds in the live test: an upstream format change that alters only the
  entry text would pass.

## Consequences
- claude-code 2.0.0..2.1.330 keeps all 9,490 changelog entries and 16 release-body entries, all
  for 2.1.146. 23 release-only bullets are gone, the 6 rewordings among them, as in Renovate.
- A `relgap registry update` from a release older than this change fails to lint the new
  claude-code entry and keeps its embedded entry (tool-resolution spec).
- The claude-code golden links `blob/0ed94698.../CHANGELOG.md` instead of `blob/HEAD/...`. Its
  entries, counts and `hidden` count are unchanged.
- A golden_ref pins changelog-file sources only. Release bodies, branch files read through a ref
  template (terraform, awscli) and per-minor files on the default branch (kubectl) still read live
  content. Give such a tool a golden_ref when upstream starts editing its released notes.
