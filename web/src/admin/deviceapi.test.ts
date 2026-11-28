import { describe, expect, it } from 'vitest';
import { apiBody, apiForm, apiStatusText, fingerprintText, type DeviceApiView } from './manage';

const view: DeviceApiView = {
  enabled: true,
  base_url: 'https://dev.example',
  username: 'monitor',
  password: 'set',
  tls_pin_sha256: '',
  interval_s: 120,
  public_receiver: true,
  public_antenna: false,
  public_system: true,
  public_skyplot: false,
  public_signal_env: false,
  public_position: false,
  public_identifiers: false,
  status: 'unauthorized',
  last_ok: '',
  last_error: 'state/modules: HTTP 401',
  last_error_kind: 'unauthorized',
  last_error_at: '2026-11-24T12:00:00Z',
};

describe('device API form', () => {
  it('starts from the stored block with an empty password; defaults are public', () => {
    const f = apiForm(view);
    expect(f.password).toBe('');
    expect(f.publicAntenna).toBe(false);
    expect(f.interval).toBe('120');
    const d = apiForm(null);
    expect([d.publicReceiver, d.publicAntenna, d.publicSystem, d.publicSkyplot, d.publicSignalEnv]).toEqual([true, true, true, true, true]);
    expect(f.publicSignalEnv).toBe(false);
  });

  it('leaves an untyped password out and checks the interval and user', () => {
    const b = apiBody(apiForm(view));
    expect(b.ok).toBe(true);
    if (b.ok) {
      expect(b.body).not.toHaveProperty('password');
      expect(b.body).not.toHaveProperty('tls_pin_sha256');
      expect(b.body.public_antenna).toBe(false);
      expect(b.body.public_signal_env).toBe(false);
    }
    const typed = apiBody({ ...apiForm(view), password: 'pw-1234' });
    expect(typed.ok && typed.body.password).toBe('pw-1234');
    const bad = apiBody({ ...apiForm(view), interval: '5', username: ' ' });
    expect(bad.ok).toBe(false);
    if (!bad.ok) expect(Object.keys(bad.errors).sort()).toEqual(['interval_s', 'username']);
  });

  it('status and fingerprint texts', () => {
    expect(apiStatusText(view)).toBe('API: unauthorized');
    expect(apiStatusText({ ...view, status: 'unreachable' })).toBe('API: unreachable');
    expect(apiStatusText({ ...view, status: 'ok' })).toBe('API: last OK');
    expect(fingerprintText('ab01cd')).toBe('AB:01:CD');
  });
});
