// Copies prefs that older versions kept only in localStorage to the server, which git needs.
// The local copy is deleted once the server has it, so this runs at most once per value.
export async function migrateLegacyPrefs({ keys, serverPrefs, storage, save }) {
  const patch = {};
  for (const k of keys) {
    if (serverPrefs?.[k]) continue;
    const v = storage.getItem(`pref.${k}`);
    if (v) patch[k] = v;
  }
  if (!Object.keys(patch).length) return {};
  try {
    await save(patch);
  } catch {
    // Keep the local copy; the next start tries again.
    return {};
  }
  for (const k of Object.keys(patch)) storage.removeItem(`pref.${k}`);
  return patch;
}
