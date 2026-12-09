// @vitest-environment jsdom
import React from 'react';
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/react';
import type { DownloadTask } from '../types';
import { SeriesAccordionCard, GroupedSeries } from './SeriesAccordionCard';

afterEach(cleanup);

function task(id: string, overrides: Partial<DownloadTask> = {}): DownloadTask {
  const now = new Date('2024-01-01T00:00:00Z').toISOString();
  return {
    id,
    title: 'Show',
    episode: `第${id}集`,
    sourceName: 'src',
    sourceUrl: '',
    filePath: '',
    tempDir: '',
    status: 'completed',
    totalSegments: 1,
    downloadedSegments: 1,
    totalBytes: 100,
    speedBytesSec: 0,
    progress: 100,
    errorMsg: '',
    createdAt: now,
    updatedAt: now,
    ...overrides,
  };
}

function buildGroup(): GroupedSeries {
  const tasks = [task('1'), task('2')];
  return {
    title: '测试剧集',
    tasks,
    totalEpisodes: 2,
    completedCount: 2,
    activeCount: 0,
    failedCount: 0,
    pausedCount: 0,
    totalBytes: 200,
    downloadedSegments: 2,
    totalSegments: 2,
    speedBytesSec: 0,
    avgProgress: 100,
    isAllCompleted: true,
    sourceNames: ['src'],
    latestCreatedAt: Date.now(),
  };
}

function baseProps(group: GroupedSeries) {
  return {
    group,
    isExpanded: false,
    selectedTaskIds: new Set<string>(),
    onToggleExpand: vi.fn(),
    onToggleSelectSeries: vi.fn(),
    onToggleSelectTask: vi.fn(),
    onPlaySeries: vi.fn(),
    onOpenMergeModal: vi.fn(),
    onPauseSeries: vi.fn(),
    onResumeSeries: vi.fn(),
    onPlayTask: vi.fn(),
    onPauseTask: vi.fn(),
    onResumeTask: vi.fn(),
    onRetryTask: vi.fn(),
    onTopTask: vi.fn(),
    onDeleteTask: vi.fn(),
    onCopyPath: vi.fn(),
    onCopyUrl: vi.fn(),
    calculateETA: () => null,
    getVideoStreamUrl: () => '',
    formatBytes: () => '0 MB',
    formatSpeed: () => '0 B/s',
    getStatusBadge: () => null,
  };
}

describe('SeriesAccordionCard', () => {
  it('renders title, episode count and completed badge', () => {
    const group = buildGroup();
    render(<SeriesAccordionCard {...baseProps(group)} />);
    expect(screen.getByText('测试剧集')).toBeTruthy();
    expect(screen.getByText(/共 2 集/)).toBeTruthy();
    expect(screen.getByText(/全部已完成 \(2\/2\)/)).toBeTruthy();
  });

  it('fires onToggleSelectSeries when the select-all control is clicked', () => {
    const group = buildGroup();
    const props = baseProps(group);
    render(<SeriesAccordionCard {...props} />);
    fireEvent.click(screen.getByTitle('勾选整部剧集'));
    expect(props.onToggleSelectSeries).toHaveBeenCalledWith(group.tasks);
  });
});
