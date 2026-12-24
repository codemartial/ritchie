#!/bin/bash
# setup.sh WORK [SKILL_MD]: prepare a benchmark work directory. WORK receives the task statements and their
# rules, the checkout steps, the judge files, the Ritchie skill with the installed rcrun written into its run
# command, empty record tables, the toolchain versions, and WORK/cargo, the Cargo home of the Rust sessions.
# WORK/cargo/vendor holds tiny_http 0.12.0 and its dependencies at the versions and checksums of
# vendor/Cargo.lock, downloaded once from crates.io with WORK/cargo/home as CARGO_HOME, and
# WORK/cargo/home/config.toml replaces crates.io with that directory and sets Cargo offline. SKILL_MD defaults to the
# skill of the repository, skill/SKILL.md.
set -eu
H=$(cd "$(dirname "$0")/.." && pwd)
W=${1:?usage: setup.sh WORK [SKILL_MD]}; skill=${2:-$H/../../skill/SKILL.md}
for c in go rustc cargo bun rcc rcrun perl curl nc; do command -v "$c" >/dev/null || { echo "setup: $c is not on PATH" >&2; exit 1; }; done
mkdir -p "$W/tasks" "$W/steps" "$W/judge" "$W/skill/ritchie"
cp "$H"/tasks/*.md "$W/tasks/"
cp "$H"/checkout/steps/*.md "$W/steps/"
cp "$H/checkout/rubric.md" "$H/checkout/judge-prompt.md" "$W/judge/"
rcrun=$(command -v rcrun)
# The eval session has rcc and rcrun installed, so the build instructions of the public skill give way to
# the installed rcrun's absolute path.
perl -0pe 's/From the repository root, which holds `src\/`, pass the source on standard\ninput:/Pass the source on standard input:/; s/The compiler commands `rcc` and `rcrun` are built once from.*?Pass\nthe source on standard input:/Pass the source on standard input:/s; s/From the repository root, install `rcc` and `rcrun` into Go.s bin\ndirectory, which must be on `PATH`:\n\n```sh\ngo -C src install .\/cmd\/rcc .\/cmd\/rcrun\n```\n\n/`rcc` and `rcrun` are installed and on `PATH`.\n\n/; s{^rcrun --diagnostics}{\@RCRUN\@ --diagnostics}mg; s{`rcrun --diagnostics}{`\@RCRUN\@ --diagnostics}g; s{\@RCRUN\@|go run \./src/cmd/rcrun}{'"$rcrun"'}g' \
  "$skill" > "$W/skill/ritchie/SKILL.md"
grep -qF "$rcrun --diagnostics=jsonl" "$W/skill/ritchie/SKILL.md" || { echo "setup: no run command found in $skill" >&2; exit 1; }
[ -e "$W/agents.tsv" ] || printf 'agent\tmodel\tlang\tkind\tname\n' > "$W/agents.tsv"
[ -e "$W/tokens.tsv" ] || printf 'agent\ttokens\ttools\tms\tattempts\tnote\n' > "$W/tokens.tsv"
[ -e "$W/steps.tsv" ] || printf 'agent\tmodel\tlang\trun\tstep\ttokens\ttools\tms\tattempts\tlines\tnote\n' > "$W/steps.tsv"
[ -e "$W/claims.tsv" ] || printf 'agent\ttask\tclaim\tattempts\n' > "$W/claims.tsv"
export CARGO_HOME=$W/cargo/home
if [ ! -d "$W/cargo/vendor" ]; then
  mkdir -p "$CARGO_HOME" "$W/cargo/resolve/src"
  cp "$H/vendor/Cargo.toml" "$H/vendor/Cargo.lock" "$W/cargo/resolve/"
  cp "$H/vendor/src/main.rs" "$W/cargo/resolve/src/"
  (cd "$W/cargo/resolve" && cargo vendor --locked --versioned-dirs "$W/cargo/vendor.tmp" >"$W/cargo/vendor.log" 2>&1) && mv "$W/cargo/vendor.tmp" "$W/cargo/vendor"
fi
printf '[source.crates-io]\nreplace-with = "vendored-sources"\n\n[source.vendored-sources]\ndirectory = "%s"\n\n[net]\noffline = true\n' "$W/cargo/vendor" > "$CARGO_HOME/config.toml"
(cd "$W/cargo/resolve" && cargo build --release --offline --locked -q) || { echo "setup: tiny_http does not build offline from $W/cargo/vendor" >&2; exit 1; }
rm -rf "$W/cargo/resolve/target"
repo=$(cd "$H/../.." && pwd)
{ date '+date %F'; go version; rustc --version; cargo --version; printf 'bun %s\n' "$(bun --version)"
  printf 'ritchie %s%s\n' "$(git -C "$repo" rev-parse --short HEAD)" "$(git -C "$repo" diff --quiet HEAD -- src && echo '' || echo ' with uncommitted changes under src/')"
  printf 'rcc %s\nrcrun %s\nskill %s\n' "$(command -v rcc)" "$rcrun" "$skill"; printf 'crates %s\n' "$(ls "$W/cargo/vendor" | tr '\n' ' ')"; } > "$W/versions.txt"
cat "$W/versions.txt"
