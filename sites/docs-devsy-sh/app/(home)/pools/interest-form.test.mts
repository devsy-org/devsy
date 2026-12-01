import assert from 'node:assert/strict';
import { test } from 'node:test';
import { JSDOM } from 'jsdom';
import { act, createElement } from 'react';
import { InterestForm } from './interest-form.tsx';

const EMAIL = 'pools-retry@example.invalid';

function enterDetails(form: HTMLFormElement) {
  const email = form.querySelector<HTMLInputElement>('#pools-email');
  const consent = form.querySelector<HTMLInputElement>('#pools-consent');
  assert.ok(email && consent);
  const setValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set;
  assert.ok(setValue);
  setValue.call(email, EMAIL);
  email.dispatchEvent(new window.Event('input', { bubbles: true }));
  consent.click();
}

test('resubmitting with the same email and consent clears both errors after a successful submission', async (t) => {
  const dom = new JSDOM('<div id="root"></div>');
  const globals = {
    window: dom.window,
    document: dom.window.document,
    HTMLInputElement: dom.window.HTMLInputElement,
    IS_REACT_ACT_ENVIRONMENT: true,
  };
  Object.assign(globalThis, globals);
  const { createRoot } = await import('react-dom/client');
  const container = document.querySelector('#root');
  assert.ok(container);
  const root = createRoot(container);
  t.after(async () => {
    await act(() => root.unmount());
    dom.window.close();
    for (const key of Object.keys(globals)) Reflect.deleteProperty(globalThis, key);
  });
  const fetch = t.mock.method(globalThis, 'fetch', async () => new Response(null, { status: 200 }));

  await act(() => root.render(createElement(InterestForm)));
  const form = container.querySelector<HTMLFormElement>('.pools-form');
  assert.ok(form);
  const status = form.querySelector('[role="status"]');
  assert.ok(status);
  await act(() => enterDetails(form));
  await act(() => form.requestSubmit());
  assert.equal(fetch.mock.callCount(), 1);
  assert.equal(form.querySelector('[role="status"]'), status);
  assert.match(status.textContent, /Thanks/);

  await act(() => form.requestSubmit());
  assert.equal(fetch.mock.callCount(), 1);
  assert.equal(form.querySelectorAll('[aria-invalid="true"]').length, 2);
  assert.equal(status.textContent.trim(), '');

  await act(() => enterDetails(form));
  assert.equal(form.querySelectorAll('[aria-invalid="true"]').length, 0);
  assert.equal(form.querySelectorAll('.pools-error:not([hidden])').length, 0);
  await act(() => form.requestSubmit());
  assert.equal(fetch.mock.callCount(), 2);
  assert.match(status.textContent, /Thanks/);
});
