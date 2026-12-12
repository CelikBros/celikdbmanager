#!/bin/sh
# Exports a commit of the repository the working folder is in into a new
# folder, and checks what a build will use there (release/build.sh runs it,
# for the first build and for the signer's):
#
#   release/export.sh COMMIT FOLDER
#
# - The export is the commit's files, byte for byte, and nothing else: every
#   file the commit's tree holds is there with exactly its blob's bytes
#   (git hash-object --no-filters, against git ls-tree), and no other file or
#   folder is. So an attribute or an export rule from outside the commit (or
#   an export-subst or export-ignore of the commit's own .gitattributes)
#   cannot change what is built: the export is refused.
# - The commit holds regular files only (no link, no submodule), each named
#   by a path git does not quote (printable ASCII).
# - go mod verify checks that the module cache's unpacked folders (which the
#   build reads, and which nothing else checks at build time) and its zips
#   still have the hashes the cache recorded when it downloaded them. It does
#   not read go.sum: the build itself refuses a module whose recorded hash is
#   not the one the commit's go.sum gives ("checksum mismatch ... SECURITY
#   ERROR"). Both together tie what the build reads to go.sum.
#
# The git commands of the export read no settings of this computer's git: not
# the system's (GIT_CONFIG_NOSYSTEM, and GIT_ATTR_NOSYSTEM for attributes),
# not the account's (GIT_CONFIG_GLOBAL; git 2.32 or later is required, the
# first that reads it), and none given through the environment
# (GIT_CONFIG_PARAMETERS, GIT_CONFIG_COUNT and GIT_CONFIG are unset). They
# read the repository's own objects only, as they are: replace objects are
# off (GIT_NO_REPLACE_OBJECTS), and the variables that point git at other
# objects or another repository are unset (GIT_DIR, GIT_WORK_TREE,
# GIT_COMMON_DIR, GIT_INDEX_FILE, GIT_OBJECT_DIRECTORY,
# GIT_ALTERNATE_OBJECT_DIRECTORIES, GIT_REPLACE_REF_BASE, GIT_NAMESPACE; the
# "git" manual, ENVIRONMENT VARIABLES). (GIT_EXEC_PATH, where git finds the
# programs of its commands, is left: every command here is built into git.)
# GIT_CONFIG matters to "git config" itself, which reads only the file it
# names (git-config, ENVIRONMENT). A repository with
# grafts, alternates or a shallow history is refused, and so is one whose own
# settings name a filter driver (a filter runs a program on every file it is
# named for) or whose .git/info/attributes is not empty: the commit's own
# .gitattributes naming a filter then finds no driver, and the file is
# exported as it is. The line ends are given (LF): a setting that turns LF
# into CRLF would change the screens' bytes.
#
# What these checks guard against: this computer's git settings, and
# accidents. They cannot guard against somebody who can write the
# repository's .git or run programs as the account that builds (that account
# can read the signing key anyway). The defence against that is the build
# from a fresh clone, the second build on another computer (release/RELEASE.md,
# step 5), and the carrier's check.
set -eu
LC_ALL=C
export LC_ALL

die() {
	printf 'release/export.sh: refused: %s\n' "$*" >&2
	exit 1
}

[ $# -eq 2 ] || {
	echo 'usage: release/export.sh COMMIT FOLDER' >&2
	exit 2
}
commit=$1
dest=$2
[ ! -e "$dest" ] || die "$dest exists"

# git, with no settings of this computer's and none of the variables that
# point it elsewhere.
plain_git() (
	unset GIT_CONFIG_PARAMETERS GIT_CONFIG_COUNT GIT_CONFIG GIT_DIR GIT_WORK_TREE GIT_COMMON_DIR GIT_INDEX_FILE \
		GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_REPLACE_REF_BASE GIT_NAMESPACE
	GIT_CONFIG_NOSYSTEM=1
	GIT_ATTR_NOSYSTEM=1
	GIT_CONFIG_GLOBAL=/dev/null
	GIT_NO_REPLACE_OBJECTS=1
	export GIT_CONFIG_NOSYSTEM GIT_ATTR_NOSYSTEM GIT_CONFIG_GLOBAL GIT_NO_REPLACE_OBJECTS
	exec git "$@"
)

version=$(plain_git --version) || die "git is not found"
major=$(printf '%s\n' "$version" | sed -n 's/^git version \([0-9][0-9]*\)\.\([0-9][0-9]*\).*$/\1/p')
minor=$(printf '%s\n' "$version" | sed -n 's/^git version \([0-9][0-9]*\)\.\([0-9][0-9]*\).*$/\2/p')
[ -n "$major" ] && [ -n "$minor" ] || die "the version of git cannot be read from \"$version\""
[ "$major" -gt 2 ] || { [ "$major" -eq 2 ] && [ "$minor" -ge 32 ]; } ||
	die "git $major.$minor is older than 2.32, which is required (the first that reads GIT_CONFIG_GLOBAL)"

root=$(plain_git rev-parse --show-toplevel)
gitdir=$(plain_git rev-parse --absolute-git-dir)
common=$(plain_git rev-parse --path-format=absolute --git-common-dir)
[ ! -e "$common/info/grafts" ] ||
	die "the repository has grafts ($common/info/grafts), which give commits other parents; build from a fresh clone"
[ ! -e "$common/objects/info/alternates" ] ||
	die "the repository reads objects from another one (alternates, $common/objects/info/alternates); build from a fresh clone made without --reference or --shared"
[ ! -e "$common/shallow" ] ||
	die "the repository is a shallow clone ($common/shallow); build from a full clone"
filters=$(plain_git config --get-regexp '^filter\.' | sed 's/ .*//' || true)
[ -z "$filters" ] ||
	die "the repository's settings name filter drivers ($(printf '%s' "$filters" | tr '\n' ' ')), which would run during the export; build from a fresh clone"
for attributes in "$gitdir/info/attributes" "$common/info/attributes"; do
	[ ! -s "$attributes" ] ||
		die "the repository has attributes of its own ($attributes), which the export would read; build from a fresh clone"
done
tab=$(printf '\t')

tree=$(plain_git -C "$root" ls-tree -r --full-tree "$commit") || die "git ls-tree $commit failed"
[ -n "$tree" ] || die "the commit $commit holds no file"
odd=$(printf '%s\n' "$tree" | grep -Ev "^100(644|755) blob [0-9a-f]+$tab[!-~]([ -~]*[!-~])?\$" || true)
if [ -n "$odd" ]; then
	printf '%s\n' "$odd" | head -20 >&2
	die "the commit holds something other than regular files of printable ASCII names (above)"
fi
case "$tree" in
*"$tab\""*) die "the commit holds a path git quotes" ;;
esac
paths=$(printf '%s\n' "$tree" | sed "s/^[^$tab]*$tab//")
want=$(printf '%s\n' "$tree" | sed "s/^[0-9]* blob \\([0-9a-f]*\\)$tab.*\$/\\1/")

mkdir "$dest"
plain_git -c core.autocrlf=false -c core.eol=lf archive --format=tar -o "$dest.tar" "$commit"
(cd "$dest" && tar -xf "../${dest##*/}.tar")
rm "$dest.tar"

cd "$dest"
have=$(printf '%s\n' "$paths" | plain_git --git-dir="$gitdir" --work-tree=. hash-object --no-filters --stdin-paths) ||
	die "a file of the commit is missing from the export"
[ "$have" = "$want" ] || die "the export's files are not the commit's, byte for byte (an attribute or an export rule changed them)"
listed=$(printf '%s\n' "$paths" | sort)
found=$(find . ! -type d -print | sed 's|^\./||' | sort)
[ "$listed" = "$found" ] || die "the export holds files the commit does not hold, or lacks some it holds"
[ -z "$(find . -type d -empty -print)" ] || die "the export holds an empty folder, which the commit cannot hold"

go mod verify ||
	die "the module cache's folders or zips are not what the cache recorded when it downloaded them (go mod verify, above)"
