#!/bin/bash
# Synthetic adapter for the replay: dispatches on the ticket slug.
set -euo pipefail
cd "${DEVAGENT_REPO}"
case "${DEVAGENT_TICKET_SLUG}" in
  simple-fix)
    perl -pi -e 's/\bteh\b/the/g' README.md
    git add README.md
    msg='fix(readme): typo teh -> the'
    ;;
  scope-violation|scope-violation-b)
    printf 'out of scope change %s\n' "${DEVAGENT_TICKET_SLUG}" >> other.txt
    git add other.txt
    msg='chore: out of scope change'
    ;;
  *)
    echo "adapter: unexpected ticket slug ${DEVAGENT_TICKET_SLUG}" >&2
    exit 2
    ;;
esac
export GIT_AUTHOR_DATE='2026-12-24T12:00:00+08:00'
export GIT_COMMITTER_DATE='2026-12-24T12:00:00+08:00'
git -c user.name=devagent -c user.email=devagent@example.invalid commit -q -m "${msg}"
