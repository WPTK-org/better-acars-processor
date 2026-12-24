#!/usr/bin/env bash
# Makes the draft release of a tag and fails unless every file is on it.
#   GH_TOKEN=... GH_REPO=owner/name TAG=v3.1 draft-release.sh NOTES FILE...
# When an upload fails, gh leaves the draft with some of the files, and the next
# run would put a second one of the same name beside it. So an older draft of the
# tag goes first. A release that is published stays as it is.
set -euo pipefail

notes="$1"
shift

older="$(gh api --paginate "repos/$GH_REPO/releases" \
  --jq '.[] | select(.tag_name == env.TAG) | "\(.id) \(.draft)"')"
while read -r id draft; do
  if [ -z "$id" ]; then continue; fi
  if [ "$draft" != true ]; then
    echo "::error::$TAG is published already"
    exit 1
  fi
  echo "deleting the older draft $id of $TAG"
  gh api --method DELETE "repos/$GH_REPO/releases/$id"
done <<< "$older"

flags=(--draft --verify-tag)
case "$TAG" in
  *-*) flags+=(--prerelease) ;;
esac
# Always a draft: a human reads it and publishes it.
gh release create "$TAG" "${flags[@]}" --title "$TAG" --notes-file "$notes" "$@"

attached="$(gh release view "$TAG" --json assets \
  --jq '[.assets[] | select(.state == "uploaded")] | length')"
if [ "$attached" != "$#" ]; then
  echo "::error::the draft has $attached files, not $#"
  exit 1
fi
echo "the draft has its $# files"
