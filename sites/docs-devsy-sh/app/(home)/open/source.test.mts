import assert from 'node:assert/strict';
import { test } from 'node:test';
import { appLink, sourceFromHash } from './source';

test('reads a repository from the fragment', () => {
  const source = 'https://github.com/devsy-org/examples@subpath:devsy/jupyter';
  assert.equal(sourceFromHash(`#${source}`), source);
  assert.equal(sourceFromHash(`#${encodeURIComponent(source)}`), source);
});

test('refuses anything but a plain https repository', () => {
  for (const hash of [
    '',
    '#',
    '#javascript:alert(1)',
    '#http://github.com/a/b',
    '#devsy://open?source=x',
    '#https://github.com',
    '#https://user@github.com/a/b',
    '#https:///user:token@example.com/a/b',
    '#https:///github.com@evil.example/org/repo',
    '#https://github.com/a/b?x=1',
    '#https://github.com/a/%20b c',
    '#https%3A%2F%2Fgithub.com%2Fa%2F%ZZ',
    '#https://github.com/a/<b>',
  ]) {
    assert.equal(sourceFromHash(hash), null, hash);
  }
});

test('passes only the repository to the app', () => {
  assert.equal(
    appLink('https://github.com/a/b&ide=none'),
    'devsy://open?source=https%3A%2F%2Fgithub.com%2Fa%2Fb%26ide%3Dnone',
  );
});
