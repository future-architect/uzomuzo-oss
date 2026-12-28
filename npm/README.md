# uzomuzo

Detect abandoned and end-of-life dependencies that CVE-based scanners don't flag, and rank which ones to remove first.

```bash
npx uzomuzo scan pkg:npm/request@2.88.2
```

This package is a small launcher. The binary comes from one of its optional dependencies, `@uzomuzo/<platform>-<arch>`, and is the same file as in the [GitHub release](https://github.com/future-architect/uzomuzo-oss/releases) of that version. There is no install script, and the launcher downloads nothing.

`uzomuzo diet` needs a separate binary that is not in this package.

Documentation: <https://github.com/future-architect/uzomuzo-oss>
