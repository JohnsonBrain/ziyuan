// @vitest-environment jsdom
import React from 'react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup, waitFor } from '@testing-library/react';

vi.mock('../context/AuthContext', () => ({
  useAuth: () => ({
    showAuthModal: true,
    authModalMode: 'login',
    closeAuthModal: vi.fn(),
    login: vi.fn().mockResolvedValue(undefined),
    register: vi.fn().mockResolvedValue(undefined),
  }),
}));
vi.mock('../services/api', () => ({
  api: { getCaptcha: vi.fn(), login: vi.fn(), register: vi.fn() },
}));

import { AuthModal } from './AuthModal';
import { api } from '../services/api';

const getCaptcha = api.getCaptcha as unknown as ReturnType<typeof vi.fn>;

beforeEach(() => {
  getCaptcha.mockReset();
  getCaptcha.mockResolvedValue({ captchaId: 'c1', captchaSvg: 'data:image/svg+xml;base64,AAAA' });
});
afterEach(cleanup);

describe('AuthModal', () => {
  it('renders the login view and fetches a captcha', async () => {
    render(<AuthModal />);
    expect(screen.getByText('影视控制台用户登录')).toBeTruthy();
    await waitFor(() => expect(getCaptcha).toHaveBeenCalled());
  });

  it('switches to the register view via the tab', () => {
    render(<AuthModal />);
    fireEvent.click(screen.getByText('新用户注册'));
    expect(screen.getByText('创建新账户')).toBeTruthy();
  });
});
