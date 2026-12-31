package org.remote.probe;

// Used only before opening the first peer. Browser network discovery can
// remain empty for the lifetime of a page created without a default route.
// Wait for a stable route and refresh the bundled page at most once.
final class ReceiverStartup {
    enum Action { WAIT, RELOAD, START, EXPIRED, IGNORE }

    private final int generation;
    private long deadline, route, reloadAt;
    private boolean refresh, loading, reloadStarted, finished;

    ReceiverStartup(int generation, long now, boolean offlinePage) {
        this.generation = generation;
        deadline = now + 6200;
        refresh = offlinePage;
    }

    void lost(long network) {
        if (network == route) route = 0;
    }

    void pageStarted() {
        if (loading) reloadStarted = true;
    }

    Action advance(int id, long now, long network, boolean pageFinished) {
        if (finished || id != generation) return finish(Action.IGNORE);
        if (now >= deadline) return finish(Action.EXPIRED);
        if (loading) {
            // A late, repeated onPageFinished for the old copy of the
            // same local URL must not open a peer while reload is pending.
            if (!reloadStarted || !pageFinished) return Action.WAIT;
            return finish(network == 0 ? Action.EXPIRED : Action.START);
        }
        if (network == 0) {
            route = 0;
            refresh = true;
            return Action.WAIT;
        }
        if (!refresh) return finish(Action.START);
        if (network != route) {
            route = network;
            reloadAt = now + 250;
        }
        if (now < reloadAt) return Action.WAIT;
        loading = true;
        deadline = now + 1200;
        return Action.RELOAD;
    }

    long nextCheck(long now) {
        if (loading) return deadline - now;
        return Math.min(deadline - now, route == 0 ? 1000 : reloadAt - now);
    }

    private Action finish(Action result) {
        finished = true;
        return result;
    }
}
