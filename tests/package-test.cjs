// 回归守卫：插件商店校验 ZIP 内库名以及 checksums.txt 中的附件名称。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const root = path.resolve(__dirname, '..');
const makefile = fs.readFileSync(path.join(root, 'Makefile'), 'utf8').replace(/\r\n/g, '\n');
const build = fs.readFileSync(path.join(root, 'build-linux.sh'), 'utf8');
const workflow = fs.readFileSync(path.join(root, '.github/workflows/linux.yml'), 'utf8');
const variables = Object.fromEntries([...makefile.matchAll(/^(\w+)\s*(?:\?=|=)\s*(.+)$/gm)].map(match => [match[1], match[2]]));
variables.VERSION = '0.8.5';
const expand = value => value.replace(/\$\((\w+)\)/g, (_, name) => expand(variables[name]));
const recipe = makefile.split('package: build\n')[1].split('\n\n')[0];
const commands = recipe.split('\n').map(line => line.trim()).filter(line => line && !line.startsWith('#')).map(expand);

test('archive contains the CPA versioned library at the root', () => {
  assert.equal(expand(variables.PACKAGE_LIBRARY), 'codex-carpool-v0.8.5.so');
  assert.ok(commands.includes('cp dist/codex-carpool_0.8.5.so dist/package/codex-carpool-v0.8.5.so'));
  const zip = commands.find(line => line.includes('zip -9 '));
  assert.equal(zip, 'cd dist/package && zip -9 ../codex-carpool_0.8.5_linux_amd64.zip codex-carpool-v0.8.5.so README.md VERSION LICENSE.ip2region.md');
  assert.ok(!zip.includes('codex-carpool_0.8.5.so'));
});

test('repackaging cannot retain a rejected library from an existing archive', () => {
  const remove = commands.indexOf('rm -f dist/codex-carpool_0.8.5_linux_amd64.zip');
  const zip = commands.findIndex(line => line.includes('zip -9 '));
  assert.ok(remove >= 0 && remove < zip);
});

test('checksums use release asset basenames after creating the archive', () => {
  const checksums = commands.indexOf('cd dist && sha256sum codex-carpool_0.8.5.so codex-carpool_0.8.5_linux_amd64.zip > checksums.txt');
  assert.ok(checksums > commands.findIndex(line => line.includes('zip -9 ')));
  assert.match(build, /test -s dist\/checksums\.txt/);
  assert.match(build, /tee "\$\{archive_file\}\.sha256" < dist\/checksums\.txt/);
  assert.ok(!build.includes('sha256sum "$plugin_file" "$archive_file"'));
});

test('CI uploads checksums with the archive', () => {
  assert.match(workflow, /path: \|\s+dist\/codex-carpool_\*_linux_amd64\.zip\s+dist\/checksums\.txt/);
});
