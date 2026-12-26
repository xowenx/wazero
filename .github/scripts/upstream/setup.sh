#!/usr/bin/env bash
# Shared by the upstream jobs. Inputs are pinned and verified before extraction.
set -euo pipefail

fetch() {
  curl --fail --silent --show-error --location --retry 3 --max-time 300 "$1" -o "$2"
  printf '%s  %s\n' "$3" "$2" | sha256sum --check -
}

install_moonbit() {
  local version='1.0.0-rc3%2B59b6157b9'
  export MOON_HOME
  MOON_HOME=$(mktemp -d)
  export PATH="$MOON_HOME/bin:$PATH"
  (
    cd "$MOON_HOME"
    fetch "https://cli.moonbitlang.com/binaries/$version/moonbit-linux-x86_64.tar.gz" sdk.tar.gz \
      578dae6dfa7abb5d2a3e7c5072457daeacfeb0ae025623a987a576d43cc10e74
    fetch "https://cli.moonbitlang.com/cores/core-$version.tar.gz" core.tar.gz \
      29b5deb23d0deee17dfac59f71a68e74df41d5c6fc3a94a8029a50404c88c5e8
    tar -xzf sdk.tar.gz
    tar -xzf core.tar.gz -C lib
    chmod +x bin/* bin/internal/tcc
    ln -sfn moon bin/moonx
    moon version --all
    moon -C lib/core bundle --warn-list -a --target "$1"
  )
}
