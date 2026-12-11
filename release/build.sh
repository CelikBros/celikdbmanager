#!/bin/sh
# Builds the release archives of one version from the commit that is checked
# out, and writes beside each archive its checksum and its manifest (not yet
# signed: release-tool sign is the owner's step, release/RELEASE.md).
#
#   release/build.sh VERSION OUTPUT-FOLDER
#
# The tree must be exactly the commit (no changed and no untracked file), and
# the tag VERSION must name that commit. The build does not use the working
# tree: it exports the commit into a new temporary folder, checks the export
# against the commit and the module cache's folders against the hashes the
# cache recorded (release/export.sh), and builds there, where the go command
# refuses a module whose recorded hash is not the one go.sum names. So
# nothing ignored (node_modules, an old build) and nothing changed on the way
# enters the archive. The same commit, toolchains and lockfile give the same
# bytes on every run and in every folder. Nothing here asks for or prints a secret.
set -eu

# The targets, one per line: another system or architecture is one more line
# (the archive check in release-tool reads Linux programs; another system
# needs its reader of the version there).
TARGETS='
linux/amd64
'

PROGRAM=celikdbmanager
VERSION_VAR=github.com/CelikBros/celikdbmanager/internal/product.Version

say() { printf 'release/build.sh: %s\n' "$*"; }
die() {
	printf 'release/build.sh: refused: %s\n' "$*" >&2
	exit 1
}

[ $# -eq 2 ] || {
	echo 'usage: release/build.sh VERSION OUTPUT-FOLDER   (for example: release/build.sh v0.1.0 ../out)' >&2
	exit 2
}
version=$1
out=$2

# A canonical version: vMAJOR.MINOR.PATCH[-pre-release], no build metadata.
# (release-tool checks the leading zeros of pre-release numbers as well.)
printf '%s\n' "$version" | grep -Eq '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$' ||
	die "the version $version is not vMAJOR.MINOR.PATCH[-pre-release]"

root=$(git rev-parse --show-toplevel 2>/dev/null) || die "this is not inside a git working tree"
cd "$root"

say "checking that the tree is exactly a commit"
# Before anything of the tree is read or run: no file may be marked so that
# git status does not look at it. git ls-files -v marks a tracked file "H";
# "S" is skip-worktree, a lower-case letter assume-unchanged, and others are
# unmerged, removed or changed entries (git-ls-files, options -t and -v).
marked=$(git ls-files -v | grep -v '^H ' || true)
if [ -n "$marked" ]; then
	printf '%s\n' "$marked" | head -20 >&2
	die "files of the tree are marked skip-worktree or assume-unchanged, or are not plain tracked files (above), so git status would not show their changes; clear the marks (git update-index --no-skip-worktree --no-assume-unchanged) or use a fresh clone"
fi
changes=$(git status --porcelain=v1 --untracked-files=all)
if [ -n "$changes" ]; then
	printf '%s\n' "$changes" | head -20 >&2
	die "the working tree differs from its commit (above); a release is built from a commit only"
fi
commit=$(git rev-parse --verify 'HEAD^{commit}')
tagged=$(git rev-parse -q --verify "refs/tags/$version^{commit}" || true)
[ "$tagged" = "$commit" ] || die "the tag $version does not name the checked-out commit $commit"
epoch=$(git log -1 --format=%ct "$commit")
say "commit $commit, tag $version, commit time $epoch"

tmp=$(mktemp -d "${TMPDIR:-/tmp}/cdm-release.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' INT TERM HUP

say "checking the toolchains"
# The build reads no settings of this computer's Go: no environment file, no
# workspace, no toolchain download, no cgo, the base instruction set, and no
# program of its own in the place of the build cache (GOCACHEPROG).
export GOTOOLCHAIN=local GOENV=off GOWORK=off GOFLAGS=-mod=readonly CGO_ENABLED=0 GOAMD64=v1 GOARM64=v8.0
unset GOEXPERIMENT GOOS GOARCH GOCACHEPROG 2>/dev/null || true
# Nor of its Node and npm: no options given to every node (NODE_OPTIONS), and
# an empty file in the place of the account's npm settings and another in the
# place of the installation's (npm's documentation, "npmrc": the per-user and
# the global config file, which npm_config_userconfig and
# npm_config_globalconfig name; npm refuses one file named as both). The
# project's own web/.npmrc, if the commit holds one, is part of the commit.
unset NODE_OPTIONS
: >"$tmp/npmrc-user"
: >"$tmp/npmrc-global"
export NPM_CONFIG_USERCONFIG="$tmp/npmrc-user" NPM_CONFIG_GLOBALCONFIG="$tmp/npmrc-global"
export TZ=UTC LC_ALL=C SOURCE_DATE_EPOCH="$epoch"
want_go="go$(sed -n 's/^go \([0-9][0-9.]*\)[[:space:]]*$/\1/p' go.mod)"
have_go=$(go env GOVERSION) || die "go is not found"
[ "$have_go" = "$want_go" ] || die "Go $want_go is required (the go line of go.mod); found $have_go"
want_node=$(tr -d '\r' <release/toolchain | sed -n 's/^node=//p')
want_npm=$(tr -d '\r' <release/toolchain | sed -n 's/^npm=//p')
have_node=$(node --version) || die "node is not found"
have_npm=$(npm --version) || die "npm is not found"
[ "$have_node" = "$want_node" ] || die "Node $want_node is required (release/toolchain); found $have_node"
[ "$have_npm" = "$want_npm" ] || die "npm $want_npm is required (release/toolchain); found $have_npm"
say "Go $have_go, Node $have_node, npm $have_npm"

# What this run makes in the output folder, removed again when the run is
# refused or fails after it began making it: a refused archive is not left
# beside the good ones, and the same folder serves the next run. Only names
# that did not exist when the run began are listed (checked below), and the
# folder itself only when this run made it and it is empty again.
made=''
made_out=''
cleanup() {
	status=$?
	[ -z "$tmp" ] || rm -rf "$tmp"
	if [ "$status" -ne 0 ]; then
		for f in $made; do
			rm -f "$out/$f"
		done
		[ -z "$made_out" ] || rmdir "$out" 2>/dev/null || true
	fi
}
trap cleanup EXIT
trap 'exit 1' INT TERM HUP

[ -d "$out" ] || made_out=yes
mkdir -p "$out"
out=$(cd "$out" && pwd)
for target in $TARGETS; do
	name="$PROGRAM-$version-${target%/*}-${target#*/}"
	for f in "$name.tar.gz" "$name.tar.gz.sha256" "$name.manifest" "$name.manifest.sig"; do
		[ ! -e "$out/$f" ] || die "$out/$f exists; the files of a version are never replaced"
	done
done

say "exporting the commit into $tmp/src and checking it"
# The export is the commit's files, byte for byte and nothing else, and the
# module cache's folders are what the cache recorded when it downloaded them
# (release/export.sh); the builds below refuse a recorded hash that is not
# the one go.sum names (GOFLAGS=-mod=readonly, above). The script is the
# commit's own (the tree is exactly the commit, above; release-tool sign
# compares it with the commit's blob as well).
sh release/export.sh "$commit" "$tmp/src"
cd "$tmp/src"

say "building the screens from the lockfile"
(
	cd web
	npm ci --no-audit --no-fund --ignore-scripts
	# The bundler's account of the modules it bundled, which the notices
	# read (web/build/bundleAccount.ts).
	CDM_BUNDLE_ACCOUNT="$tmp/bundle.json" npm run build
)
[ -f internal/webui/dist/index.html ] || die "the screens' build left no internal/webui/dist/index.html"
[ -s "$tmp/bundle.json" ] || die "the screens' build wrote no account of what it bundled"
# The placeholder the screens' build puts back is the repository's, not a
# file of the screens: neither the program nor the archive carries it.
rm -f internal/webui/dist/.gitkeep

say "building the release tool"
tool="$tmp/release-tool$(go env GOEXE)"
go build -trimpath -buildvcs=false -o "$tool" ./release/cmd/release-tool

for target in $TARGETS; do
	os=${target%/*}
	arch=${target#*/}
	name="$PROGRAM-$version-$os-$arch"
	exe=$(GOOS=$os GOARCH=$arch go env GOEXE)
	stage="$tmp/stage/$name"
	mkdir -p "$stage"
	say "building $os/$arch"
	# -w drops debugging information; the symbol table stays, which is how
	# the archive check reads the stamped version.
	GOOS=$os GOARCH=$arch go build -trimpath -buildvcs=false \
		-ldflags "-w -X $VERSION_VAR=${version#v}" \
		-o "$stage/$PROGRAM$exe" ./cmd/celikdbmanager
	cp LICENSE "$stage/LICENSE"
	# The licences of the code of others in the program and the screens:
	# the modules the program's build information lists, the packages the
	# bundler's account names.
	"$tool" notices -program "$stage/$PROGRAM$exe" -goroot "$(go env GOROOT)" -modcache "$(go env GOMODCACHE)" \
		-web web -bundle "$tmp/bundle.json" -o "$stage/THIRD-PARTY-NOTICES"
	# The screens as the program embeds them, for a door that serves them
	# itself (the archive check compares the two).
	cp -R internal/webui/dist "$stage/screens"
	printf 'version=%s\ncommit=%s\nos=%s\narch=%s\n' "$version" "$commit" "$os" "$arch" >"$stage/RELEASE"
	if [ "$os" = linux ]; then
		# The service units: stand-alone mode's, and panel mode's service
		# with its two socket units (the release tool checks all four).
		mkdir "$stage/systemd"
		cp release/systemd/celikdbmanager.service release/systemd/celikdbmanager-panel.service \
			release/systemd/celikdbmanager-panel-http.socket release/systemd/celikdbmanager-panel-control.socket \
			"$stage/systemd/"
	fi
	say "packing $name.tar.gz"
	made="$made $name.tar.gz $name.tar.gz.sha256 $name.manifest"
	"$tool" pack -mtime "$epoch" -exec "$PROGRAM$exe" -o "$out/$name.tar.gz" "$stage"
	say "checking the archive and writing its checksum and manifest"
	"$tool" manifest -version "$version" -commit "$commit" -os "$os" -arch "$arch" "$out/$name.tar.gz"
	say "$out/$name.tar.gz"
	cat "$out/$name.tar.gz.sha256"
done
say "done; the manifests are not signed yet"
