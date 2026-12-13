import { describe, expect, it } from 'vitest';
import { formatDuration, getDateRange } from '@/lib/formatters';

describe('formatDuration', () => {
  it.each([
    [null, '—'],
    [undefined, '—'],
    [0, '0 сек'],
    [12, '12 сек'],
    [185.5, '3 мин 6 сек'],
    [240, '4 мин'],
    [3600, '1 ч'],
    [3720, '1 ч 2 мин'],
    [90_000, '1 д 1 ч'],
  ])('formats %s as %s', (input, expected) => {
    expect(formatDuration(input)).toBe(expected);
  });
});

describe('getDateRange', () => {
  const today = new Date(2026, 11, 13, 12);

  it.each([
    [1, '2026-12-13'],
    [7, '2026-12-07'],
    [30, '2026-11-14'],
    [90, '2026-09-15'],
  ])('includes exactly %i calendar days through today', (days, from) => {
    expect(getDateRange(days, today)).toEqual({ from, to: '2026-12-13' });
  });

  it('handles an inclusive range over a leap day', () => {
    expect(getDateRange(7, new Date(2024, 2, 1, 12))).toEqual({
      from: '2024-02-24',
      to: '2024-03-01',
    });
  });
});
