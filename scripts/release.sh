#!/usr/bin/env sh
set -eu

TAG="${1:-v0.2.0}"
OUT_DIR="${2:-dist/release}"

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
REPO_ROOT=$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)
cd "$REPO_ROOT"

mkdir -p "$OUT_DIR"
OUT_ABS=$(CDPATH= cd -- "$OUT_DIR" && pwd)
STAGE_DIR=$(mktemp -d)
trap 'rm -rf "$STAGE_DIR"' EXIT

for target in \
	"linux amd64" \
	"linux arm64" \
	"darwin amd64" \
	"darwin arm64" \
	"windows amd64"
do
	set -- $target
	os="$1"
	arch="$2"
	pkg="dalil-guard_${TAG}_${os}_${arch}"
	pkg_dir="${STAGE_DIR}/${pkg}"
	mkdir -p "$pkg_dir"

	bin="dalil-guard"
	if [ "$os" = "windows" ]; then
		bin="dalil-guard.exe"
	fi

	echo "Building ${pkg}..."
	CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build \
		-trimpath \
		-ldflags="-s -w -X main.version=${TAG}" \
		-o "${pkg_dir}/${bin}" \
		./cmd/dalil-guard

	cp README.md LICENSE "$pkg_dir/"

	if [ "$os" = "windows" ]; then
		if command -v zip >/dev/null 2>&1; then
			(cd "$STAGE_DIR" && zip -rq "${OUT_ABS}/${pkg}.zip" "$pkg")
		else
			python3 - "$STAGE_DIR" "${OUT_ABS}/${pkg}.zip" "$pkg" <<'PY'
import os, sys, zipfile
stage_dir, out_zip, pkg = sys.argv[1], sys.argv[2], sys.argv[3]
base = os.path.join(stage_dir, pkg)
with zipfile.ZipFile(out_zip, "w", compression=zipfile.ZIP_DEFLATED) as zf:
    for root, _, files in os.walk(base):
        for fn in sorted(files):
            full = os.path.join(root, fn)
            rel = os.path.relpath(full, stage_dir)
            zf.write(full, rel)
PY
		fi
	else
		tar -C "$STAGE_DIR" -czf "${OUT_ABS}/${pkg}.tar.gz" "$pkg"
	fi
done

(
	cd "$OUT_ABS"
	rm -f SHA256SUMS.txt
	sha256sum *.tar.gz *.zip > SHA256SUMS.txt
	sha256sum -c SHA256SUMS.txt
)
ls -lh "$OUT_ABS"
