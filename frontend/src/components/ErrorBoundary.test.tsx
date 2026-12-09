// @vitest-environment jsdom
import React from 'react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/react';
import { ErrorBoundary } from './ErrorBoundary';

function Bomb(): React.ReactElement {
  throw new Error('kaboom');
}

let locationStub: { reload: ReturnType<typeof vi.fn>; href: string };
let originalLocation: Location;

beforeEach(() => {
  vi.spyOn(console, 'error').mockImplementation(() => {});
  locationStub = { reload: vi.fn(), href: '' };
  originalLocation = window.location;
  Object.defineProperty(window, 'location', {
    configurable: true,
    writable: true,
    value: locationStub,
  });
});

afterEach(() => {
  cleanup();
  Object.defineProperty(window, 'location', {
    configurable: true,
    writable: true,
    value: originalLocation,
  });
  vi.restoreAllMocks();
});

describe('ErrorBoundary', () => {
  it('renders children when there is no error', () => {
    render(
      <ErrorBoundary>
        <div>ok-content</div>
      </ErrorBoundary>
    );
    expect(screen.getByText('ok-content')).toBeTruthy();
  });

  it('shows the fallback and error message when a child throws', () => {
    render(
      <ErrorBoundary>
        <Bomb />
      </ErrorBoundary>
    );
    expect(screen.getByText('页面运行遇到异常')).toBeTruthy();
    expect(screen.getByText(/kaboom/)).toBeTruthy();
  });

  it('reloads the page from the reload button', () => {
    render(
      <ErrorBoundary>
        <Bomb />
      </ErrorBoundary>
    );
    fireEvent.click(screen.getByRole('button', { name: /直接刷新页面/ }));
    expect(locationStub.reload).toHaveBeenCalledTimes(1);
  });

  it('resets to the root path from the clear-cache button', () => {
    render(
      <ErrorBoundary>
        <Bomb />
      </ErrorBoundary>
    );
    fireEvent.click(screen.getByRole('button', { name: /清理缓存并重载/ }));
    expect(locationStub.href).toBe('/');
  });
});
