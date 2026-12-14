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
#   scripts/rebase-onto-upstream.sh            # fetch origin/main, rebase, verify
#   scripts/rebase-onto-upstream.sh v1.2.3     # rebase onto a specific ref
#
# The rebase stops at the first conflicting layer, so you can see which
# layer conflicts and resolve just that one, then `git rebase --continue`.
set -euo pipefail

BRANCH="${1:-origin/main}"
cd "$(git rev-parse --show-toplevel)"
git fetch -q origin || true

echo "==> rebasing feat/meta-feeds-clean onto $BRANCH"
git rebase "$BRANCH"

echo "==> verifying every layer builds (in a scratch worktree)"
for sha in $(git rev-list --reverse "$BRANCH"..HEAD); do
  printf '  %s ' "$(git rev-parse --short "$sha")"
  rm -rf /tmp/rebase-verify
  git worktree add -q /tmp/rebase-verify "$sha" >/dev/null 2>&1
  (cd /tmp/rebase-verify && go build ./... >/dev/null 2>&1) \
    && echo OK \
    || { echo FAILED; git worktree remove --force /tmp/rebase-verify; exit 1; }
  git worktree remove --force /tmp/rebase-verify
done

echo "==> layers:"
git log --oneline "$BRANCH"..HEAD
echo "Done. Push with: git push --force-with-lease origin feat/meta-feeds-clean"
