#!/usr/bin/env bash
# Package the Roku app and send it to the TV.
#   roku/install.sh              build dist/hespera-roku.zip and install it
#   roku/install.sh --build      build only
#
# The TV must be in developer mode (README, "On a Roku TV"). Its address, its
# developer password and the Hespera server's address are read from
# ~/.config/hespera/roku.env ($HESPERA_ROKU_ENV overrides the path):
#   ROKU_HOST=192.168.1.50
#   ROKU_PASSWORD=...
#   HESPERA_SERVER=http://192.168.1.20:8080
# Installing opens the app on the TV, over whatever is on it.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ZIP="$HERE/../dist/hespera-roku.zip"
CONFIG="${HESPERA_ROKU_ENV:-$HOME/.config/hespera/roku.env}"

ROKU_HOST="" ROKU_PASSWORD="" HESPERA_SERVER=""
if [ -f "$CONFIG" ]; then
  # shellcheck disable=SC1090
  . "$CONFIG"
elif [ "${1:-}" != "--build" ]; then
  echo "no $CONFIG: see the top of roku/install.sh for what goes in it" >&2
  exit 1
fi

# The app's version is Hespera's own, so the TV shows which
# server it was built beside.
VERSION="$(cat "$HERE/../VERSION")"
STAGE="$(mktemp -d)"
trap 'rm -rf -- "$STAGE"' EXIT
cp -R "$HERE/source" "$HERE/components" "$HERE/images" "$HERE/fonts" "$STAGE/"
sed -e "s/^major_version=.*/major_version=$(echo "$VERSION" | cut -d. -f1)/" \
    -e "s/^minor_version=.*/minor_version=$(echo "$VERSION" | cut -d. -f2)/" \
    -e "s/^build_version=.*/build_version=$(echo "$VERSION" | cut -d. -f3)/" \
    "$HERE/manifest" > "$STAGE/manifest"
printf '%s' "$HESPERA_SERVER" > "$STAGE/server.txt"

mkdir -p "$(dirname "$ZIP")"
rm -f -- "$ZIP"
# manifest must sit at the top of the zip, so it is made from inside the folder.
( cd "$STAGE" && zip -qr - . ) > "$ZIP"
echo "built $(realpath "$ZIP")"
[ "${1:-}" = "--build" ] && exit 0

[ -n "$ROKU_HOST" ] && [ -n "$ROKU_PASSWORD" ] || { echo "$CONFIG needs ROKU_HOST and ROKU_PASSWORD" >&2; exit 1; }

# The password goes to curl on stdin, never in its arguments, where any local
# user could read it.
ESCAPED="${ROKU_PASSWORD//\\/\\\\}"
ESCAPED="${ESCAPED//\"/\\\"}"
REPLY="$(printf 'user = "rokudev:%s"\n' "$ESCAPED" | curl -sS --max-time 90 --digest -K - \
  -F "mysubmit=Install" -F "archive=@$ZIP" -w '\nHTTP %{http_code}\n' "http://$ROKU_HOST/plugin_install")" || {
  echo "couldn't reach the TV's installer at http://$ROKU_HOST. Is it on, and in developer mode?" >&2
  exit 1
}

# The TV answers 200 for a refused app too: only its own words say it worked.
case "$REPLY" in
  *"HTTP 401"*) echo "the TV refused the password in $CONFIG" >&2; exit 1 ;;
  *"Install Failure"*) echo "the TV refused the app:" >&2; grep -o 'Install Failure[^"<]*' <<<"$REPLY" | sort -u >&2; exit 1 ;;
  *"Install Success"*) echo "installed on $ROKU_HOST" ;;
  *"Identical to previous version"*) echo "$ROKU_HOST already has this build" ;;
  *) echo "the TV's answer wasn't understood; look at the TV. It said:" >&2; sed -e 's/<[^>]*>//g' <<<"$REPLY" | grep -v '^[[:space:]]*$' | tail -20 >&2; exit 1 ;;
esac
