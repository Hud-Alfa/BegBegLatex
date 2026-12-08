// Which PDF build the viewer shows. GET /status carries lastGoodBuildId (the build /pdf serves);
// its buildId is the latest attempt, which is not a PDF while running or after an error.
// Older servers send neither lastGoodBuildId nor X-BegBeg-Build, so both fall back.

export function lastGoodOf(status) {
  if (!status) return null;
  if (status.lastGoodBuildId) return status.lastGoodBuildId;
  return status.state === 'done' && status.buildId ? status.buildId : null;
}

// fetchPdf(buildId?) -> bytes (with optional .buildId) | null on 404.
// Returns {bytes, buildId}; buildId null means "unknown", so the next done event reloads.
export async function fetchLastGoodPdf(fetchPdf, status) {
  const good = status?.lastGoodBuildId || null;
  if (good) {
    const bytes = await fetchPdf(good);
    if (bytes?.length) return { bytes, buildId: bytes.buildId || good };
    // 404: that build is no longer retained, a newer one replaced it.
  }
  const bytes = await fetchPdf(undefined);
  if (!bytes?.length) return { bytes: null, buildId: null };
  return { bytes, buildId: bytes.buildId || (good ? null : lastGoodOf(status)) };
}
