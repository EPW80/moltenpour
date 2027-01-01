import { execFileSync } from 'node:child_process';
import { existsSync, readFileSync } from 'node:fs';
import { dirname, isAbsolute, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = fileURLToPath(new URL('../', import.meta.url));
const files = [...new Set(execFileSync('git', [
  'ls-files', '-z', '--cached', '--others', '--exclude-standard',
], { cwd: root, encoding: 'utf8' }).split('\0').filter(Boolean))];
const errors = [];
const markdown = new Map();

function markdownLines(path) {
  if (markdown.has(path)) return markdown.get(path);
  let fence;
  const lines = readFileSync(path, 'utf8').split(/\r?\n/).map((line) => {
    const marker = line.match(/^\s{0,3}(`{3,}|~{3,})(.*)$/);
    if (fence) {
      if (marker && marker[1][0] === fence[0] && marker[1].length >= fence.length && !marker[2].trim()) fence = undefined;
      return '';
    }
    if (!marker) return line;
    fence = marker[1];
    return '';
  });
  markdown.set(path, lines);
  return lines;
}

function headings(path) {
  const anchors = new Set();
  for (const line of markdownLines(path)) {
    const heading = line.match(/^\s{0,3}#{1,6}\s+(.+?)\s*#*\s*$/)?.[1];
    if (!heading) continue;
    const slug = heading.toLowerCase().replace(/[^\p{L}\p{N}\p{M} _-]/gu, '').replace(/ /g, '-');
    let anchor = slug;
    for (let suffix = 1; anchors.has(anchor); suffix++) anchor = `${slug}-${suffix}`;
    anchors.add(anchor);
  }
  return anchors;
}

function checkLink(source, line, target) {
  if (/^(?:[a-z][a-z\d+.-]*:|\/)/i.test(target)) return;
  const [path, fragment] = target.split('#', 2);
  const location = `${relative(root, source)}:${line}`;
  try {
    const destination = path ? resolve(dirname(source), decodeURIComponent(path)) : source;
    const relpath = relative(root, destination);
    if (isAbsolute(relpath) || relpath === '..' || relpath.startsWith('../') || !existsSync(destination)) {
      errors.push(`${location} missing local target ${target}`);
    } else if (fragment && destination.endsWith('.md') && !headings(destination).has(decodeURIComponent(fragment))) {
      errors.push(`${location} missing heading ${target}`);
    }
  } catch (error) {
    if (!(error instanceof URIError)) throw error;
    errors.push(`${location} invalid link encoding ${target}`);
  }
}

for (const file of files) {
  const path = resolve(root, file);
  if (!existsSync(path)) continue;
  if (file.endsWith('.md')) {
    for (const [index, line] of markdownLines(path).entries()) {
      const prose = line.replace(/`[^`]*`/g, '');
      const links = prose.matchAll(/\]\(\s*(?:<([^>]+)>|([^\s)]+))(?:\s+["'][^"']*["'])?\s*\)/g);
      for (const link of links) checkLink(path, index + 1, link[1] ?? link[2]);
      const definition = prose.match(/^\s{0,3}\[[^\]]+\]:\s*(?:<([^>]+)>|(\S+))/);
      if (definition) checkLink(path, index + 1, definition[1] ?? definition[2]);
    }
  }
  if (/^\.github\/workflows\/[^/]+\.ya?ml$/.test(file)) {
    for (const [index, line] of readFileSync(path, 'utf8').split(/\r?\n/).entries()) {
      const action = line.match(/^\s*(?:-\s+)?uses:\s*["']?([^\s"'#]+)/)?.[1];
      if (action && !action.startsWith('./') && !/@(?:[a-f0-9]{40}|sha256:[a-f0-9]{64})$/i.test(action)) {
        errors.push(`${file}:${index + 1} unpinned action ${action}`);
      }
    }
  }
}

if (errors.length) {
  console.error(errors.join('\n'));
  process.exitCode = 1;
} else {
  console.log('Preflight passed for relative Markdown links and action pins.');
}
