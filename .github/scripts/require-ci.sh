#!/usr/bin/env bash
# Fails unless the ci workflow succeeded on main for the given commit. It waits
# for a run that has not finished: a tag cannot be used twice, so one that was
# pushed a little early must not be lost.
#   GH_TOKEN=... GH_REPO=owner/name require-ci.sh COMMIT
# Only the run of the push to main counts. A commit inside a merged branch is on
# main too, but at most its pull request was tested.
set -euo pipefail

commit="$1"
while true; do
  if run="$(gh api --method GET "repos/$GH_REPO/actions/workflows/ci.yaml/runs" \
    -f branch=main -f event=push -f head_sha="$commit" \
    --jq '.workflow_runs[0] // empty | "\(.status) \(.conclusion) \(.html_url)"')"; then
    read -r status conclusion url <<< "${run:-missing}"
  else # gh has said why; the next question may be answered
    status="not known (GitHub did not answer the question)"
  fi
  case "$status" in
    completed)
      if [ "$conclusion" = success ]; then
        echo "ci succeeded on $commit: $url"
        exit 0
      fi
      echo "::error::ci on $commit finished as $conclusion: $url"
      exit 1
      ;;
    missing) limit=300 ;; # a run appears within seconds of the push
    *) limit=3600 ;;
  esac
  if [ "$SECONDS" -ge "$limit" ]; then
    echo "::error::ci on $commit is still $status after $((limit / 60)) minutes"
    exit 1
  fi
  echo "ci on $commit is $status, waiting"
  sleep 20
done
