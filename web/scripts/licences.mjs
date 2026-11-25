// Vite plugin: ships the licence text of every npm package whose code ends
// up in the production bundle (the Svelte runtime, uPlot and whatever they
// pull in). The packages are read from the bundle itself (modules from
// node_modules with rendered code), so a new runtime dependency is covered
// without editing a list. Each licence file is copied unmodified to
// assets/licences/<package>-LICENSE.txt ("/" in a scoped name becomes "__"),
// next to an index.txt naming each package's version. The build fails when a
// bundled package has no licence file.

import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

const LICENCE_FILE = /^licen[cs]e(\.(md|txt))?$/i;

/** The package directory and name of a module id inside node_modules, else null. */
export function packageOf(id) {
  const norm = id.replace(/\\/g, '/');
  const at = norm.lastIndexOf('/node_modules/');
  if (at < 0) return null;
  const rest = norm.slice(at + '/node_modules/'.length).split('/');
  const name = rest[0].startsWith('@') ? `${rest[0]}/${rest[1]}` : rest[0];
  return { name, dir: norm.slice(0, at + '/node_modules/'.length) + name };
}

/** @returns {import('vite').Plugin} */
export function thirdPartyLicences() {
  return {
    name: 'third-party-licences',
    apply: 'build',
    generateBundle(_options, bundle) {
      const pkgs = new Map();
      for (const out of Object.values(bundle)) {
        if (out.type !== 'chunk') continue;
        for (const [id, mod] of Object.entries(out.modules)) {
          const p = packageOf(id);
          if (p && mod.renderedLength > 0) pkgs.set(p.name, p.dir);
        }
      }
      const index = [];
      for (const name of [...pkgs.keys()].sort()) {
        const dir = pkgs.get(name);
        const file = readdirSync(dir).find((f) => LICENCE_FILE.test(f));
        if (!file) this.error(`bundled package ${name} has no licence file in ${dir}`);
        const { version, license } = JSON.parse(readFileSync(join(dir, 'package.json'), 'utf8'));
        const fileName = `assets/licences/${name.replace('/', '__')}-LICENSE.txt`;
        this.emitFile({ type: 'asset', fileName, source: readFileSync(join(dir, file)) });
        index.push(`${name} ${version} (${license ?? 'see file'}): /${fileName}`);
      }
      this.emitFile({
        type: 'asset',
        fileName: 'assets/licences/index.txt',
        source: `Third-party packages bundled in this web app and their licence texts.\n\n${index.join('\n')}\n`,
      });
    },
  };
}
