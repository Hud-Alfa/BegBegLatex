import { describe, it, expect, vi } from 'vitest';
import { migrateLegacyPrefs } from '../../src/renderer/lib/legacy-prefs.js';

function store(data) {
  const m = new Map(Object.entries(data));
  return { getItem: (k) => m.get(k) ?? null, removeItem: (k) => m.delete(k), has: (k) => m.has(k) };
}
const keys = ['authorName', 'authorEmail'];

describe('migrateLegacyPrefs', () => {
  it('sends missing values to the server once and clears the local copy', async () => {
    const storage = store({ 'pref.authorName': 'Ada', 'pref.authorEmail': 'ada@example.com' });
    const save = vi.fn().mockResolvedValue({});
    const moved = await migrateLegacyPrefs({ keys, serverPrefs: {}, storage, save });
    expect(save).toHaveBeenCalledWith({ authorName: 'Ada', authorEmail: 'ada@example.com' });
    expect(moved.authorName).toBe('Ada');
    expect(storage.has('pref.authorName')).toBe(false);
    await migrateLegacyPrefs({ keys, serverPrefs: {}, storage, save });
    expect(save).toHaveBeenCalledTimes(1);
  });

  it('does not overwrite what the server already has', async () => {
    const storage = store({ 'pref.authorName': 'Old', 'pref.authorEmail': 'o@example.com' });
    const save = vi.fn().mockResolvedValue({});
    await migrateLegacyPrefs({ keys, serverPrefs: { authorName: 'Ada' }, storage, save });
    expect(save).toHaveBeenCalledWith({ authorEmail: 'o@example.com' });
  });

  it('keeps the local copy when the save fails', async () => {
    const storage = store({ 'pref.authorName': 'Ada' });
    const save = vi.fn().mockRejectedValue(new Error('down'));
    expect(await migrateLegacyPrefs({ keys, serverPrefs: {}, storage, save })).toEqual({});
    expect(storage.has('pref.authorName')).toBe(true);
  });
});
