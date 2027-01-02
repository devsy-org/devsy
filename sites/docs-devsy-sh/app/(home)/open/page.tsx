import type { Metadata } from 'next';
import { OpenLink } from './open-link';

export const metadata: Metadata = {
  title: 'Open in Devsy',
  robots: { index: false },
};

export default function Page() {
  return (
    <div className="mx-auto flex w-full max-w-xl flex-1 flex-col items-center justify-center gap-6 px-6 py-24 text-center">
      <h1 className="text-3xl font-semibold">Open in Devsy</h1>
      <OpenLink />
    </div>
  );
}
