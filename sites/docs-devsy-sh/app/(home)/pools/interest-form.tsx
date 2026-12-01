'use client';

import { Fragment, useCallback, useLayoutEffect, useRef, useState, type FormEvent } from 'react';
import {
  FORM_NAME,
  HONEYPOT_NAME,
  REMOVAL_ADDRESS,
  ROLES,
  interestMode,
  interestProvider,
} from './interest';

type Status = 'idle' | 'sending' | 'sent' | 'error';
type Errors = { email?: string; consent?: string };

const EMAIL_ERROR = 'Enter a valid email address.';
const CONSENT_ERROR = 'Please agree so we can email you.';
const SENT_MESSAGE = 'Thanks. We have your details.';
const FAILED_MESSAGE = 'That did not go through. Please try again later.';

function field(form: HTMLFormElement, name: string): HTMLInputElement {
  return form.elements.namedItem(name) as HTMLInputElement;
}

function validate(form: HTMLFormElement): Errors {
  const errors: Errors = {};
  const email = field(form, 'email');
  if (!email.value.trim() || !email.validity.valid) errors.email = EMAIL_ERROR;
  if (!field(form, 'consent').checked) errors.consent = CONSENT_ERROR;
  return errors;
}

function readValues(form: HTMLFormElement) {
  return {
    email: field(form, 'email').value.trim(),
    company: field(form, 'company').value.trim(),
    role: (form.elements.namedItem('role') as HTMLSelectElement).value,
    consent: field(form, 'consent').checked,
    botField: field(form, HONEYPOT_NAME).value,
  };
}

function StaticNetlifyForm() {
  return (
    <form name={FORM_NAME} method="POST" data-netlify="true" netlify-honeypot={HONEYPOT_NAME} hidden>
      <input type="hidden" name="form-name" value={FORM_NAME} />
      <input name={HONEYPOT_NAME} />
      <input type="email" name="email" />
      <input name="company" />
      <input name="role" />
      <input type="checkbox" name="consent" />
    </form>
  );
}

function PrivacyNote() {
  return (
    <p className="pools-note">
      We store your email address and, if you give them, your company and role. Netlify, our form host,
      stores these submissions for us, with the date and time you sent the form and technical details such as your IP address. We use them only to contact
      you about Devsy Pools. We do not sell them or share them with other companies. Netlify passes each
      submission to Akismet, a spam filter, to check it for spam. To have your data
      deleted, email <a className="pools-inline-link" href={`mailto:${REMOVAL_ADDRESS}`}>{REMOVAL_ADDRESS}</a>.
    </p>
  );
}

function FieldError({ id, message }: { id: string; message?: string }) {
  return (
    <p id={id} className="pools-error" hidden={!message}>
      {message}
    </p>
  );
}

function Fields({ errors }: { errors: Errors }) {
  return (
    <>
      <div className="field">
        <label htmlFor="pools-email">Work email</label>
        <input
          id="pools-email"
          type="email"
          name="email"
          autoComplete="email"
          required
          aria-invalid={errors.email ? true : undefined}
          aria-describedby="pools-email-error"
        />
        <FieldError id="pools-email-error" message={errors.email} />
      </div>
      <div className="form-row">
        <div className="field">
          <label htmlFor="pools-company">
            Company <span className="optional">(optional)</span>
          </label>
          <input id="pools-company" type="text" name="company" autoComplete="organization" />
        </div>
        <div className="field">
          <label htmlFor="pools-role">
            Role <span className="optional">(optional)</span>
          </label>
          <select id="pools-role" name="role" defaultValue="">
            <option value="">Choose a role</option>
            {ROLES.map((role) => (
              <option key={role} value={role}>
                {role}
              </option>
            ))}
          </select>
        </div>
      </div>
    </>
  );
}

function Consent({ error }: { error?: string }) {
  return (
    <div className="field pools-consent">
      <label htmlFor="pools-consent">
        <input
          id="pools-consent"
          type="checkbox"
          name="consent"
          value="yes"
          required
          aria-invalid={error ? true : undefined}
          aria-describedby="pools-consent-error"
        />
        <span>I agree that Devsy may email me about Devsy Pools.</span>
      </label>
      <FieldError id="pools-consent-error" message={error} />
    </div>
  );
}

function listenForFormEdits(form: HTMLFormElement, onEdit: (event: Event) => void) {
  form.noValidate = true;
  form.addEventListener('input', onEdit);
  form.addEventListener('change', onEdit);
  return () => {
    form.removeEventListener('input', onEdit);
    form.removeEventListener('change', onEdit);
  };
}

function useResetFocus(fieldsVersion: number) {
  const statusRef = useRef<HTMLDivElement>(null);
  const removedFocus = useRef<Element | null>(null);

  function rememberFieldFocus(form: HTMLFormElement) {
    const active = form.ownerDocument.activeElement;
    removedFocus.current =
      active?.matches('input:not([type="hidden"]), select') && form.contains(active) ? active : null;
  }

  useLayoutEffect(() => {
    const previous = removedFocus.current;
    removedFocus.current = null;
    if (previous && !previous.isConnected && previous.ownerDocument.activeElement === previous.ownerDocument.body) {
      statusRef.current?.focus({ preventScroll: true });
    }
  }, [fieldsVersion]);

  return { statusRef, rememberFieldFocus };
}

function useInterestSubmission() {
  const [status, setStatus] = useState<Status>('idle');
  const [errors, setErrors] = useState<Errors>({});
  const [fieldsVersion, setFieldsVersion] = useState(0);
  const { statusRef, rememberFieldFocus } = useResetFocus(fieldsVersion);

  const onEdit = useCallback((event: Event) => {
    const { target } = event;
    if (target instanceof HTMLInputElement) {
      const { name } = target;
      if (name === 'email' || name === 'consent') {
        setErrors((current) => (current[name] ? { ...current, [name]: undefined } : current));
      }
    }
    setStatus((current) => (current === 'sending' ? current : 'idle'));
  }, []);

  const attachForm = useCallback((form: HTMLFormElement | null) => {
    if (form) return listenForFormEdits(form, onEdit);
  }, [onEdit]);

  async function onSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    if (status === 'sending') return;
    const found = validate(form);
    setErrors(found);
    if (found.email || found.consent) {
      setStatus('idle');
      document.getElementById(found.email ? 'pools-email' : 'pools-consent')?.focus();
      return;
    }
    setStatus('sending');
    try {
      await interestProvider.submit(readValues(form));
      rememberFieldFocus(form);
      setStatus('sent');
      setFieldsVersion((version) => version + 1);
    } catch {
      setStatus('error');
    }
  }

  return {
    status: { value: status, ref: statusRef },
    fields: { version: fieldsVersion, errors },
    form: { ref: attachForm, onSubmit },
  };
}

function Form() {
  const { status, fields, form } = useInterestSubmission();

  return (
    <form
      className="pools-form"
      name={FORM_NAME}
      action="/"
      method="POST"
      netlify-honeypot={HONEYPOT_NAME}
      {...form}
    >
      <input type="hidden" name="form-name" value={FORM_NAME} />
      <Fragment key={fields.version}>
        <Fields errors={fields.errors} />
        <p className="form-hidden" aria-hidden="true">
          <label>
            Leave this field empty
            <input name={HONEYPOT_NAME} tabIndex={-1} autoComplete="off" />
          </label>
        </p>
        <Consent error={fields.errors.consent} />
      </Fragment>
      <div className="form-actions">
        <button type="submit" className="btn btn-primary" disabled={status.value === 'sending'}>
          Register interest
        </button>
      </div>
      <div
        ref={status.ref}
        tabIndex={-1}
        role="status"
        aria-live="polite"
        className="pools-status"
        data-state={status.value}
      >
        {status.value === 'sent' && SENT_MESSAGE}
        {status.value === 'error' && FAILED_MESSAGE}
      </div>
      <PrivacyNote />
    </form>
  );
}

export function InterestForm() {
  if (interestMode() === 'off') return null;
  return (
    <section id="pools-interest" className="pools-interest" aria-labelledby="pools-interest-title">
      <div className="wrap">
        <div className="section-head">
          <h2 id="pools-interest-title">Register your interest in Devsy Pools</h2>
          <p>Tell us you are interested. We use your details only to contact you about Devsy Pools.</p>
        </div>
        <Form />
        <StaticNetlifyForm />
      </div>
    </section>
  );
}
