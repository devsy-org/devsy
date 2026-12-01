import assert from 'node:assert/strict';
import { test, type TestContext } from 'node:test';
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

async function renderForm(t: TestContext) {
  const dom = new JSDOM('<button id="outside">Outside the form</button><div id="root"></div>');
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
  await act(() => root.render(createElement(InterestForm)));
  const form = container.querySelector<HTMLFormElement>('.pools-form');
  assert.ok(form);
  const status = form.querySelector<HTMLElement>('[role="status"]');
  const outside = document.querySelector<HTMLButtonElement>('#outside');
  assert.ok(status && outside);
  return { form, status, outside };
}

test('resubmitting with the same email and consent clears both errors after a successful submission', async (t) => {
  const { form, status } = await renderForm(t);
  const fetch = t.mock.method(globalThis, 'fetch', async () => new Response(null, { status: 200 }));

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

test('success focuses the status if the focused field is removed', async (t) => {
  const { form, status } = await renderForm(t);
  const response = Promise.withResolvers<Response>();
  t.mock.method(globalThis, 'fetch', () => response.promise);
  const email = form.querySelector<HTMLInputElement>('#pools-email');
  const company = form.querySelector<HTMLInputElement>('#pools-company');
  assert.ok(email && company);

  await act(() => enterDetails(form));
  email.focus();
  await act(() => form.requestSubmit());
  assert.equal(document.activeElement?.id, email.id);
  company.focus();
  await act(() => response.resolve(new Response(null, { status: 200 })));

  assert.equal(company.isConnected, false);
  assert.equal(document.activeElement?.getAttribute('role'), 'status');
  assert.match(status.textContent, /Thanks/);
});

test('success preserves focus outside the form', async (t) => {
  const { form, status, outside } = await renderForm(t);
  const response = Promise.withResolvers<Response>();
  t.mock.method(globalThis, 'fetch', () => response.promise);
  const email = form.querySelector<HTMLInputElement>('#pools-email');
  assert.ok(email);

  await act(() => enterDetails(form));
  email.focus();
  await act(() => form.requestSubmit());
  outside.focus();
  await act(() => response.resolve(new Response(null, { status: 200 })));

  assert.equal(email.isConnected, false);
  assert.equal(document.activeElement?.id, outside.id);
  assert.match(status.textContent, /Thanks/);
});
