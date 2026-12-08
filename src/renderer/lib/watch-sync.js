// The server ties a watch to the SSE client ID and releases it about 10 s after that stream goes
// away (sleep, network drop), so a reconnect with a new ID needs a fresh watch. Any reconnect may
// have missed fs events, so the project is reloaded from disk too.
// Returns the handler for each hello: fn(clientId).
export function createRewatcher({ watch, reload }) {
  let current = null;
  return (clientId) => {
    const first = current === null;
    if (clientId !== current) watch();
    current = clientId;
    if (!first) reload();
  };
}
