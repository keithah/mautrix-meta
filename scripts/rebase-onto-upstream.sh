#!/usr/bin/env bash
# Rebase the feed-mirror fork onto the latest upstream mautrix/meta.
#
# Layers (each independently revertible, in order; every layer builds
# standalone — verified 2026-12-14, and the whole stack cherry-picks
# cleanly onto upstream/main):
#   01 identity   messagix login-UA/session identity — no feed dependency
#   02 graphql    doc-id overrides + media ad id — no feed dependency
#   03 plumbing   feedcore/feedconfig/feedmedia/metaid — pure, no wiring
#   04 fbfeed     FB parse/fetch/comments/stories tray+viewer — on 02, 03
#   05 igfeed     IG parse + instameow timeline/stories client — on 02, 03
#   06 wiring     connector wiring for both bridges — on 01-05
#   07 tools      probes, Dockerfile.fork, this script, spec — no dependency
#   08 rebase     this script's verify-in-worktree step
#   09-13 fixes   placement re-archive (x2), transient-session recheck,
#                 For You rooms + followers-recent rename, stories rooms +
#                 placement race fix
#
# Usage:
#   scripts/rebase-onto-upstream.sh            # fetch upstream, rebase, verify
#   scripts/rebase-onto-upstream.sh v1.2.3     # rebase onto a specific ref
#
# The rebase stops at the first conflicting layer, so you can see which
# layer conflicts and resolve just that one, then `git rebase --continue`.
set -euo pipefail

BRANCH="${1:-upstream/main}"
cd "$(git rev-parse --show-toplevel)"
CUR="$(git branch --show-current)"
if [ "$CUR" != "feat/meta-feeds-clean" ]; then
  echo "error: run from feat/meta-feeds-clean (currently on '$CUR')" >&2
  exit 1
fi
git fetch -q origin || true
git fetch -q upstream || true

# Fast-forward guard: if the branch would need a force-push, say so
# BEFORE rewriting history (the branch is published; a blind force-push
# to a repointed PR branch is an accident waiting to happen).
if ! git merge-base --is-ancestor "$BRANCH" HEAD 2>/dev/null; then
  echo "note: rebase is not a fast-forward over $BRANCH; it will need a force-with-lease push (cd later: git push --force-with-lease)" >&2
fi
if git merge-base --is-ancestor HEAD "$BRANCH" 2>/dev/null; then
  echo "note: $BRANCH already contains this branch (nothing to rebase)" >&2
  exit 0
fi

echo "==> rebasing feat/meta-feeds-clean onto $BRANCH"
git rebase "$BRANCH"

echo "==> verifying every layer builds (in a scratch worktree)"
for sha in $(git rev-list --reverse "$BRANCH"..HEAD); do
  printf '  %s ' "$(git rev-parse --short "$sha")"
  rm -rf /tmp/rebase-verify
  git worktree add -q /tmp/rebase-verify "$sha" >/dev/null 2>&1
  if ! (cd /tmp/rebase-verify && GOEXPERIMENT=jsonv2 CGO_ENABLED=1 go build -tags goolm ./... >/dev/null 2>&1 && GOEXPERIMENT=jsonv2 CGO_ENABLED=1 go test -tags goolm ./pkg/fbfeed/ ./pkg/igfeed/ ./pkg/metaid/ ./pkg/feedcore/ ./pkg/feedmedia/ ./pkg/instameow/ ./pkg/messagix/cookies/ ./pkg/messagix/useragent/ >/dev/null 2>&1); then
    echo "FAIL $sha"
    git worktree remove --force /tmp/rebase-verify >/dev/null 2>&1 || true
    exit 1
  fi \
    && echo OK \
    || { echo FAILED; git worktree remove --force /tmp/rebase-verify; exit 1; }
  git worktree remove --force /tmp/rebase-verify
done

echo "==> layers:"
git log --oneline "$BRANCH"..HEAD
echo "Done. Push with: git push --force-with-lease origin feat/meta-feeds-clean"
