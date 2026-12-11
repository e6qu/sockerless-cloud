// check-bun-lock-duplicates.ts — fail when ui/bun.lock keeps a nested copy of
// a package that the copy its parent would otherwise reach already satisfies.
//
// Bun keeps a nested resolution through an upgrade as long as it still meets
// the parent's range, so after the hoisted copy moves on, a parent declaring
// `*` or a wide caret keeps the old one. Two copies of a library that shares
// module state between its packages break at run time: Fluent UI's
// react-motion-components-preview at 0.15.11 calling into its own stale
// react-motion 9.16.4 crashed every Azure console dialog. Delete the reported
// entries from the lock and run `bun install`.
//
// Usage: bun scripts/check-bun-lock-duplicates.ts [path/to/bun.lock]

type Entry = [string, string, { dependencies?: Record<string, string>; optionalDependencies?: Record<string, string> }?, string?];

const lockPath = process.argv[2] ?? `${import.meta.dir}/../ui/bun.lock`;
const lock = Bun.JSONC.parse(await Bun.file(lockPath).text()) as { packages: Record<string, Entry> };
const packages = lock.packages;

// splitKey turns "a/@scope/b/c" into ["a", "@scope/b", "c"].
function splitKey(key: string): string[] {
  const parts = key.split("/");
  const out: string[] = [];
  for (let i = 0; i < parts.length; i++) {
    out.push(parts[i].startsWith("@") ? `${parts[i]}/${parts[++i]}` : parts[i]);
  }
  return out;
}

function versionOf(entry: Entry): string {
  return entry[0].slice(entry[0].lastIndexOf("@") + 1);
}

// reachable is the copy of name a package at path resolves without its own
// nested copy: the nearest one along its ancestors, then the hoisted one.
function reachable(path: string[], name: string): Entry | undefined {
  for (let depth = path.length - 1; depth >= 0; depth--) {
    const found = packages[[...path.slice(0, depth), name].join("/")];
    if (found) return found;
  }
  return undefined;
}

const stale: string[] = [];
for (const [key, entry] of Object.entries(packages)) {
  const segments = splitKey(key);
  if (segments.length < 2) continue;
  const name = segments[segments.length - 1];
  const parentPath = segments.slice(0, -1);
  const parent = packages[parentPath.join("/")];
  const meta = parent?.[2];
  const range = meta?.dependencies?.[name] ?? meta?.optionalDependencies?.[name];
  if (range === undefined) continue;
  const outer = reachable(parentPath, name);
  if (!outer || versionOf(outer) === versionOf(entry)) continue;
  if (Bun.semver.satisfies(versionOf(outer), range)) {
    stale.push(`${key}: ${versionOf(entry)}, where ${parentPath.join("/")} accepts ${range} and reaches ${versionOf(outer)}`);
  }
}

if (stale.length > 0) {
  console.error(`check-bun-lock-duplicates: ${lockPath} keeps nested copies its parents do not need:`);
  for (const line of stale) console.error(`  ${line}`);
  console.error("Delete these entries from the lock and run `bun install`.");
  process.exit(1);
}
