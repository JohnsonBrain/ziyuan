// @vitest-environment jsdom
import React from 'react';
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/react';
import { VideoCard } from './VideoCard';
import type { AggregatedVideo } from '../types';

afterEach(cleanup);

function makeVideo(overrides: Partial<AggregatedVideo> = {}): AggregatedVideo {
  return {
    title: '测试剧',
    typeName: '电视剧',
    year: '2023',
    sources: [],
    ...overrides,
  } as AggregatedVideo;
}

function renderCard(video = makeVideo()) {
  const onPlay = vi.fn();
  const onDownload = vi.fn();
  const onToggleFavorite = vi.fn();
  render(
    <VideoCard
      video={video}
      isFavorited={false}
      onPlay={onPlay}
      onDownload={onDownload}
      onToggleFavorite={onToggleFavorite}
    />
  );
  return { onPlay, onDownload, onToggleFavorite, video };
}

describe('VideoCard', () => {
  it('renders the title, type and year', () => {
    renderCard();
    expect(screen.getAllByText('测试剧').length).toBeGreaterThan(0);
    expect(screen.getAllByText('电视剧').length).toBeGreaterThan(0);
    expect(screen.getByText('2023')).toBeTruthy();
  });

  it('invokes onPlay when the play control is clicked', () => {
    const { onPlay, video } = renderCard();
    fireEvent.click(screen.getByTitle('测试剧'));
    expect(onPlay).toHaveBeenCalledWith(video);
  });

  it('invokes onToggleFavorite when the favorite button is clicked', () => {
    const { onToggleFavorite, video } = renderCard();
    fireEvent.click(screen.getByTitle('加入追剧收藏'));
    expect(onToggleFavorite).toHaveBeenCalledWith(video);
  });
});
