const MAX_SOURCE_LENGTH = 2048;

function isLinkableSource(value: string): boolean {
  if (value.length > MAX_SOURCE_LENGTH) return false;
  if (!/^https:\/\/(?!\/)[!-~]+$/.test(value) || /["'`<>\\?#]/.test(value)) return false;
  if (/(^|[/:])\.\.([/@]|$)/.test(value)) return false;
  if (value.slice('https://'.length).split('/')[0].includes('@')) return false;
  try {
    const url = new URL(value);
    return url.username === '' && url.password === '' && url.hostname !== '' && url.pathname.length > 1;
  } catch {
    return false;
  }
}

export function sourceFromHash(hash: string): string | null {
  let value = hash.startsWith('#') ? hash.slice(1) : hash;
  if (/^https%3a/i.test(value)) {
    try {
      value = decodeURIComponent(value);
    } catch {
      return null;
    }
  }
  return isLinkableSource(value) ? value : null;
}

export function appLink(source: string): string {
  return `devsy://open?source=${encodeURIComponent(source)}`;
}
