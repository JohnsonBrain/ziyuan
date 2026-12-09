// @vitest-environment jsdom
import React from 'react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/react';
import { ToastProvider } from './Toast';
import { ChangePasswordModal } from './ChangePasswordModal';

vi.mock('../services/api', () => ({
  api: { changePassword: vi.fn() },
}));

import { api } from '../services/api';

const changePassword = api.changePassword as unknown as ReturnType<typeof vi.fn>;

beforeEach(() => {
  changePassword.mockReset();
  changePassword.mockResolvedValue({});
});
afterEach(cleanup);

function renderModal(onClose = vi.fn()) {
  const utils = render(
    <ToastProvider>
      <ChangePasswordModal isOpen onClose={onClose} />
    </ToastProvider>
  );
  const form = utils.container.querySelector('form') as HTMLFormElement;
  const submit = () => fireEvent.submit(form);
  const fill = (oldPw: string, newPw: string, confirmPw: string) => {
    fireEvent.change(screen.getByPlaceholderText(/原密码/), { target: { value: oldPw } });
    fireEvent.change(screen.getByPlaceholderText(/新密码（至少/), { target: { value: newPw } });
    fireEvent.change(screen.getByPlaceholderText(/再次输入新密码/), { target: { value: confirmPw } });
  };
  return { submit, fill, onClose };
}

describe('ChangePasswordModal', () => {
  it('requires the current password', () => {
    const { submit } = renderModal();
    submit();
    expect(screen.getByText('请输入当前原密码')).toBeTruthy();
  });

  it('rejects a too-short new password', () => {
    const { submit, fill } = renderModal();
    fill('oldpass', '123', '123');
    submit();
    expect(screen.getByText('新密码长度不能少于 6 位')).toBeTruthy();
  });

  it('rejects a new password equal to the old one', () => {
    const { submit, fill } = renderModal();
    fill('samepass', 'samepass', 'samepass');
    submit();
    expect(screen.getByText('新密码不能与原密码相同')).toBeTruthy();
  });

  it('rejects mismatched confirmation', () => {
    const { submit, fill } = renderModal();
    fill('oldpass', 'newpass1', 'newpass2');
    submit();
    expect(screen.getByText('两次输入的新密码不一致')).toBeTruthy();
  });

  it('calls api.changePassword on a valid submission', async () => {
    const { submit, fill } = renderModal();
    fill('oldpass', 'newpass1', 'newpass1');
    submit();
    await Promise.resolve();
    expect(changePassword).toHaveBeenCalledWith('oldpass', 'newpass1');
  });
});
