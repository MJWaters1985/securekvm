# Shared helpers. Sourced, not executed.

# lock_field NAME COLUMN -> value from sources.lock
lock_field() {
    awk -v n="$1" -v c="$2" '$1 == n { print $c }' sources.lock
}

# git_fetch_pinned NAME DIR: shallow-fetch exactly the pinned ref.
git_fetch_pinned() {
    url=$(lock_field "$1" 2)
    ref=$(lock_field "$1" 3)
    [ -n "$url" ] && [ -n "$ref" ] || { echo "no $1 in sources.lock" >&2; exit 1; }
    mkdir -p "$2"
    git -C "$2" init -q
    git -C "$2" fetch -q --depth 1 "$url" "$ref"
    git -C "$2" checkout -q FETCH_HEAD
    echo "$1: $(git -C "$2" rev-parse HEAD)"
}

# check_buildroot DIR: DIR is the pinned Buildroot, a commit or a release tag.
check_buildroot() {
    ref=$(lock_field buildroot 3)
    [ "$(git -C "$1" rev-parse HEAD)" = "$ref" ] ||
        grep -q "^export BR2_VERSION := $ref\$" "$1/Makefile" ||
        { echo "$1 is not Buildroot $ref" >&2; exit 1; }
}

# verify_or_record SUMFILE DIR: verify DIR's files against SUMFILE, or record
# them on first use (review and commit the new file).
verify_or_record() {
    if [ -f "$1" ]; then
        (cd "$2" && sha256sum -c --quiet) < "$1"
    else
        (cd "$2" && sha256sum *) > "$1"
        echo "recorded new checksums in $1 -- review and commit it"
    fi
}
