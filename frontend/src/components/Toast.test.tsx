// @vitest-environment jsdom
import React from 'react';
import { describe, it, expect, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/react';
import { ToastProvider, useToast } from './Toast';

afterEach(cleanup);

function Consumer() {
  const { success, error, info } = useToast();
  return (
    <>
      <button onClick={() => success('保存成功')}>do-success</button>
      <button onClick={() => error('发生错误')}>do-error</button>
      <button onClick={() => info('提示信息')}>do-info</button>
    </>
  );
}

function renderWithProvider() {
  return render(
    <ToastProvider>
      <Consumer />
    </ToastProvider>
  );
}

describe('ToastProvider / useToast', () => {
  it('shows a success toast', () => {
    renderWithProvider();
    fireEvent.click(screen.getByText('do-success'));
    expect(screen.getByText('保存成功')).toBeTruthy();
  });

  it('shows an error toast', () => {
    renderWithProvider();
    fireEvent.click(screen.getByText('do-error'));
    expect(screen.getByText('发生错误')).toBeTruthy();
  });

  it('shows an info toast', () => {
    renderWithProvider();
    fireEvent.click(screen.getByText('do-info'));
    expect(screen.getByText('提示信息')).toBeTruthy();
  });
});
