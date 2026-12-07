"""Says whether a stable release should become the repository's latest (#868).

Usage: release_latest.py TAG < tags

Standard input lists the tags of the repository's published full releases (no
drafts or prereleases), one per line. Prints "true" if none of their stable
tags (vX.Y.Z) is a higher version than TAG, otherwise "false", so rebuilding
an older release never takes "latest" from a newer one. Other tags in the list
are ignored. TAG must be a stable tag.
"""
import re
import sys

STABLE = re.compile(r'v(\d+)\.(\d+)\.(\d+)')


def version(tag):
    match = STABLE.fullmatch(tag.strip())
    return tuple(int(part) for part in match.groups()) if match else None


def latest(tag, tags):
    own = version(tag)
    if own is None:
        raise ValueError(f'{tag!r} is not a stable release tag')
    return all(other is None or other <= own for other in map(version, tags))


def main(argv):
    if len(argv) != 2:
        print(__doc__, file=sys.stderr)
        return 2
    try:
        result = latest(argv[1], [line for line in sys.stdin if line.strip()])
    except ValueError as err:
        print(err, file=sys.stderr)
        return 2
    print('true' if result else 'false')
    return 0


if __name__ == '__main__':
    sys.exit(main(sys.argv))
