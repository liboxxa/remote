// A peer-reflexive check can reach us from the host's TURN allocation
// before the corresponding relay candidate was signaled. Correct only
// the selected remote leg, for the lifetime of a fresh host observation.
function confirmedHostLeg(stats, receiver, now) {
    const hint = receiver.hostLeg;
    if (!hint || hint.peer !== receiver.peer || now < hint.at || now - hint.at > 2500) return stats;
    for (const transport of stats.values()) {
        if (transport.type !== 'transport' || transport.dtlsState !== 'connected') continue;
        const pair = stats.get(transport.selectedCandidatePairId);
        const remote = stats.get(pair?.remoteCandidateId);
        if (pair?.state !== 'succeeded' || !['prflx', 'relay'].includes(remote?.candidateType)) continue;
        const result = new Map(stats);
        result.set(pair.remoteCandidateId, { ...remote, candidateType: 'relay', relayProtocol: hint.protocol });
        return result;
    }
    return stats;
}

class ReceiverStats {
    constructor() {
        this.reset();
    }

    reset() {
        this.previousVideo = null;
        this.previousAudio = null;
        this.previousPair = null;
        this.recentRtt = [];
    }

    sample(video, audio, transport, pair, local, remote) {
        const videoDelta = statsDelta(video, this.previousVideo);
        const audioDelta = statsDelta(audio, this.previousAudio);
        const samePair = pair && pair.id === this.previousPair;
        const rttMs = statsNumber(pair?.currentRoundTripTime * 1000);
        // A delayed getStats result must not move the baseline back and count
        // the same frames twice when decoding stalls in the next window.
        if (!videoDelta.stale) {
            if (!samePair || !Number.isFinite(videoDelta.elapsed)) this.recentRtt = [];
            this.recentRtt = this.recentRtt.filter(entry => video.timestamp - entry.at <= 30_000).slice(-29);
            if (pair?.id && rttMs !== null) this.recentRtt.push({ at: video.timestamp, value: rttMs });
            this.previousVideo = video;
            this.previousPair = pair?.id;
        }
        if (!audioDelta.stale) this.previousAudio = audio;

        const path = local?.candidateType === 'relay' || remote?.candidateType === 'relay'
            ? 'relay' : (local?.candidateType && remote?.candidateType ? 'direct' : '');
        const protocol = local?.candidateType === 'relay' ? local.relayProtocol :
            path === 'direct' ? local.protocol : remote?.relayProtocol;
        const address = local?.address ?? '';
        const family = address.includes(':') ? 6 : /^(?:\d{1,3}\.){3}\d{1,3}$/.test(address) ? 4 : null;
        const received = videoDelta.read('packetsReceived');
        // 迟到包可使累计丢包数下降。保留其余速率指标，只把该窗口的丢包数视为 0。
        const lost = videoDelta.read('packetsLost', true);
        const emitted = videoDelta.read('jitterBufferEmittedCount');
        const decoded = videoDelta.read('framesDecoded');
        return {
            path,
            protocol: ['udp', 'tcp', 'tls'].includes(protocol) ? protocol : '',
            family,
            rttMs,
            recentMinRttMs: !videoDelta.stale && this.recentRtt.length > 1
                ? Math.min(...this.recentRtt.map(entry => entry.value)) : null,
            jitterMs: statsNumber(video.jitter * 1000),
            nacksPerSecond: statsNumber(1000 * videoDelta.read('nackCount') / videoDelta.elapsed),
            lossPercent: samePair && received >= 0 && lost >= 0 && received + lost > 0
                ? statsNumber(100 * lost / (received + lost)) : null,
            decodedFps: statsNumber(1000 * decoded / videoDelta.elapsed),
            renderedFps: statsNumber(1000 * videoDelta.read('framesRendered') / videoDelta.elapsed),
            videoKbps: statsNumber(8 * videoDelta.read('bytesReceived') / videoDelta.elapsed),
            audioKbps: statsNumber(8 * audioDelta.read('bytesReceived') / audioDelta.elapsed),
            decodeMs: decoded > 0 ? statsNumber(1000 * videoDelta.read('totalDecodeTime') / decoded) : null,
            bufferMs: emitted > 0 ? statsNumber(1000 * videoDelta.read('jitterBufferDelay') / emitted) : null,
            framesDropped: statsNumber(video.framesDropped),
            freezeCount: statsNumber(video.freezeCount),
            freezeSeconds: statsNumber(video.totalFreezesDuration),
            transportBytes: statsNumber(transport?.bytesReceived)
        };
    }
}

class ReceiverTraffic {
    constructor() {
        this.pairs = new Map();
        this.total = 0;
        this.relay = 0;
    }

    sample(stats) {
        let changed = false;
        for (const pair of stats.values()) {
            if (pair.type !== 'candidate-pair') continue;
            const local = stats.get(pair.localCandidateId)?.candidateType;
            const remote = stats.get(pair.remoteCandidateId)?.candidateType;
            const sent = statsNumber(pair.bytesSent);
            const received = statsNumber(pair.bytesReceived);
            if (!local || !remote || sent === null || received === null || !sent && !received) continue;
            const previous = this.pairs.get(pair.id);
            if (previous && pair.timestamp <= previous.timestamp) continue;
            const delta = (previous && sent >= previous.sent ? sent - previous.sent : sent) +
                (previous && received >= previous.received ? received - previous.received : received);
            this.pairs.set(pair.id, { timestamp: pair.timestamp, sent, received });
            if (!delta) continue;
            const hops = Number(local === 'relay') + Number(remote === 'relay');
            this.total += delta;
            this.relay += delta * 2 * hops;
            changed = true;
        }
        return changed;
    }
}

function statsDelta(current, previous) {
    const elapsed = current?.timestamp - previous?.timestamp;
    const sameStream = current?.id === previous?.id;
    const comparable = sameStream && elapsed > 0 && elapsed <= 3000;
    function read(field, allowNegative = false) {
        if (!comparable) return NaN;
        const before = previous[field];
        const after = current[field];
        if (!Number.isFinite(before) || !Number.isFinite(after) ||
            (!allowNegative && (before < 0 || after < before))) return NaN;
        return Math.max(0, after - before);
    }
    return { elapsed: comparable ? elapsed : NaN, stale: sameStream && elapsed <= 0, read };
}

function statsNumber(value) {
    return Number.isFinite(value) && value >= 0 && value <= Number.MAX_SAFE_INTEGER ? value : null;
}
