// @vitest-environment jsdom
import React from 'react';
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/react';
import { ConfirmModal } from './ConfirmModal';

afterEach(cleanup);

function setup(overrides: Partial<React.ComponentProps<typeof ConfirmModal>> = {}) {
  const onConfirm = vi.fn();
  const onClose = vi.fn();
  const props = { isOpen: true, message: '确定删除该任务吗？', onConfirm, onClose, ...overrides };
  const utils = render(<ConfirmModal {...props} />);
  return { onConfirm, onClose, ...utils };
}

describe('ConfirmModal', () => {
  it('renders nothing when closed', () => {
    setup({ isOpen: false });
    expect(screen.queryByText('确定删除该任务吗？')).toBeNull();
  });

  it('renders message and default button labels when open', () => {
    setup();
    expect(screen.getByText('确定删除该任务吗？')).toBeTruthy();
    expect(screen.getByRole('button', { name: '确定' })).toBeTruthy();
    expect(screen.getByRole('button', { name: '取消' })).toBeTruthy();
  });

  it('invokes onConfirm / onClose from buttons', () => {
    const { onConfirm, onClose } = setup();
    fireEvent.click(screen.getByRole('button', { name: '确定' }));
    fireEvent.click(screen.getByRole('button', { name: '取消' }));
    expect(onConfirm).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('handles Escape and Enter keyboard shortcuts', () => {
    const { onConfirm, onClose } = setup();
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
    fireEvent.keyDown(window, { key: 'Enter' });
    expect(onConfirm).toHaveBeenCalledTimes(1);
  });

  it('disables actions and ignores shortcuts while loading', () => {
    const { onConfirm, onClose } = setup({ loading: true });
    const confirmBtn = screen.getByRole('button', { name: '正在处理...' });
    expect((confirmBtn as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(confirmBtn);
    fireEvent.keyDown(window, { key: 'Escape' });
    fireEvent.keyDown(window, { key: 'Enter' });
    expect(onConfirm).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
  });
});
