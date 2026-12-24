// Fails unless npm takes each package of the lockfile in the current folder from
// the package's own address at registry.npmjs.org, and compares its hash.
import { existsSync, readFileSync } from 'node:fs';

const faults = [];
// npm reads the first instead of package-lock.json, and the second can name
// another registry, which replaces the host of every address.
for (const file of ['npm-shrinkwrap.json', '.npmrc']) {
  if (existsSync(file)) faults.push(`${file} may not be here`);
}
const { packages } = JSON.parse(readFileSync('package-lock.json', 'utf8'));
for (const [path, { version, resolved, integrity }] of Object.entries(packages)) {
  if (path === '') continue; // the project itself
  const name = path.split('node_modules/').pop();
  const own = `https://registry.npmjs.org/${name}/-/${name.split('/').pop()}-${version}.tgz`;
  if (resolved !== own) faults.push(`${path} comes from ${resolved}, not ${own}`);
  if (!integrity?.startsWith('sha512-')) faults.push(`${path} has no sha512 hash`);
}
for (const fault of faults) console.log(`::error::${fault}`);
if (faults.length > 0) process.exit(1);
console.log(`${Object.keys(packages).length - 1} packages, each from its own address at registry.npmjs.org`);
