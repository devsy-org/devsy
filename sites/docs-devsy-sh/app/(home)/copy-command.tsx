'use client';

import { useEffect, useState } from 'react';

type CopyState = 'idle' | 'copied' | 'failed';

const labels: Record<CopyState, string> = {
  idle: 'Copy',
  copied: 'Copied',
  failed: 'Select to copy',
};

const announcements: Record<CopyState, string> = {
  idle: '',
  copied: 'Command copied',
  failed: 'Copy failed. Select the command and copy it.',
};

export function CopyCommand({ label, command }: { label: string; command: string }) {
  const [state, setState] = useState<CopyState>('idle');

  useEffect(() => {
    if (state === 'idle') return;
    const timer = window.setTimeout(() => setState('idle'), 2000);
    return () => window.clearTimeout(timer);
  }, [state]);

  async function copy() {
    try {
      await navigator.clipboard.writeText(command);
      setState('copied');
    } catch {
      setState('failed');
    }
  }

  return (
    <div className="copy-command">
      <p className="copy-command-label">{label}</p>
      <div className="copy-command-row">
        <code>{command}</code>
        <button type="button" onClick={copy} aria-label={`Copy command: ${label}`}>
          <span key={state} className="copy-command-state">
            {labels[state]}
          </span>
        </button>
      </div>
      <span className="copy-command-status" role="status">
        {announcements[state]}
      </span>
    </div>
  );
}
