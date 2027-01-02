'use client';

import Link from 'next/link';
import { useSyncExternalStore } from 'react';
import { appLink, sourceFromHash } from './source';

function subscribe(onChange: () => void) {
  window.addEventListener('hashchange', onChange);
  return () => window.removeEventListener('hashchange', onChange);
}

export function OpenLink() {
  const hash = useSyncExternalStore(
    subscribe,
    () => window.location.hash,
    () => null,
  );
  if (hash === null) return null;
  const source = sourceFromHash(hash);

  return (
    <div className="flex flex-col items-center gap-4">
      {source ? (
        <>
          <p className="text-fd-muted-foreground">This link opens a new workspace for</p>
          <code className="max-w-full break-all rounded-md border bg-fd-muted px-3 py-2 text-sm">{source}</code>
          <a href={appLink(source)} className="rounded-md bg-fd-primary px-5 py-2.5 font-medium text-fd-primary-foreground">
            Open in Devsy
          </a>
          <p className="text-sm text-fd-muted-foreground">
            Devsy shows the repository and waits for you to create the workspace. Continue only if you trust it.
          </p>
        </>
      ) : (
        <p className="text-fd-muted-foreground">This link does not name a repository that Devsy can open.</p>
      )}
      <p className="text-sm text-fd-muted-foreground">
        Needs the desktop app, version 1.46.0 or later. <Link href="/docs/start-here/install" className="underline">Install Devsy</Link> or
        read <Link href="/docs/workspaces/open-in-devsy" className="underline">how these links work</Link>.
      </p>
    </div>
  );
}
