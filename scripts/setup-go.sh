#!/bin/sh

set -eu

root="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
version="${GO_VERSION:-$(tr -d '[:space:]' < "$root/.go-version")}"
os="$(uname -s | tr '[:upper:]' '[:lower:]')"
machine="$(uname -m)"

for command in curl mktemp tar; do
    if ! command -v "$command" >/dev/null 2>&1; then
        printf 'Required command not found: %s\n' "$command" >&2
        exit 1
    fi
done

if command -v sha256sum >/dev/null 2>&1; then
    checksum_command="sha256sum"
elif command -v shasum >/dev/null 2>&1; then
    checksum_command="shasum"
else
    printf 'Required command not found: sha256sum or shasum\n' >&2
    exit 1
fi

case "$machine" in
    x86_64) arch="amd64" ;;
    arm64|aarch64) arch="arm64" ;;
    *)
        printf 'Unsupported architecture: %s\n' "$machine" >&2
        exit 1
        ;;
esac

case "$version:$os:$arch" in
    1.26.5:darwin:amd64) checksum="6231d8d3b8f5552ec6cbf6d685bdd5482e1e703214b120e89b3bf0d7bf1ef725" ;;
    1.26.5:darwin:arm64) checksum="efb87ff28af9a188d0536ef5d42e63dd52ba8263cd7344a993cc48dd11dedb6a" ;;
    1.26.5:linux:amd64) checksum="5c2c3b16caefa1d968a94c1daca04a7ca301a496d9b086e17ad77bb81393f053" ;;
    1.26.5:linux:arm64) checksum="fe4789e92b1f33358680864bbe8704289e7bb5fc207d80623c308935bd696d49" ;;
    *)
        printf 'Go %s is not configured for %s/%s.\n' "$version" "$os" "$arch" >&2
        exit 1
        ;;
esac

tools="$root/.tools"
go_root="$tools/go"
go_bin="$go_root/bin/go"
expected="go$version"

if [ -x "$go_bin" ] && [ "$($go_bin env GOVERSION)" = "$expected" ]; then
    printf 'Go %s is already installed at %s\n' "$version" "$go_root"
    exit 0
fi

archive_name="go${version}.${os}-${arch}.tar.gz"
download_url="https://go.dev/dl/$archive_name"
staging="$tools/go.new"
temp_dir="$(mktemp -d "${TMPDIR:-/tmp}/code-browser-go.XXXXXX")"
archive="$temp_dir/$archive_name"

cleanup() {
    rm -rf "$temp_dir"
    rm -rf "$staging"
}
trap cleanup EXIT INT TERM

mkdir -p "$tools"
printf 'Downloading %s...\n' "$download_url"
curl --fail --location --output "$archive" "$download_url"

if [ "$checksum_command" = "sha256sum" ]; then
    actual="$(sha256sum "$archive" | cut -d ' ' -f 1)"
else
    actual="$(shasum -a 256 "$archive" | cut -d ' ' -f 1)"
fi

if [ "$actual" != "$checksum" ]; then
    printf 'Checksum mismatch for %s\n' "$archive_name" >&2
    exit 1
fi

rm -rf "$staging"
mkdir -p "$staging"
tar -xzf "$archive" -C "$staging" --strip-components=1
rm -rf "$go_root"
mv "$staging" "$go_root"

printf 'Installed Go %s at %s\n' "$version" "$go_root"
printf 'Use: export PATH="%s/bin:$PATH"\n' "$go_root"
