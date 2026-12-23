(() => {
    const web = window.chrome.webview;
    const send = (type, value = '', fields = {}) => web.postMessage({ type, value, attempt: connectionAttempt, ...fields });
    let appliedQuality = '';
    let control = false;
    let privacy = '';
    let running = false;
    const rates = ['流畅', '均衡', '清晰', '超清', '高清'];

    let connectionAttempt = 0;
    let startupCapabilities;

    async function canDecode(width, height, fps, level, bitrate) {
        try {
            const contentType = 'video/mp4; codecs="avc1.42E0' + level + '"';
            const config = { type: 'file', video: { contentType, width, height, bitrate, framerate: fps } };
            const result = await navigator.mediaCapabilities.decodingInfo(config);
            return result.supported && result.smooth;
        } catch {
            return false;
        }
    }

    async function decoderCapabilities() {
        // One driver query can hang. Keep the other results within the same startup budget.
        let timer;
        const timeout = new Promise(resolve => { timer = setTimeout(() => resolve(false), 1500); });
        const probe = (...args) => Promise.race([canDecode(...args), timeout]);
        const results = await Promise.all([
            probe(1920, 1080, 120, '33', 26000000), probe(2560, 1440, 60, '33', 32000000),
            probe(2560, 1600, 60, '33', 32000000), probe(3840, 2160, 30, '33', 36000000),
            probe(3840, 2160, 60, '34', 50000000), probe(3840, 2160, 120, '3C', 80000000)
        ]);
        clearTimeout(timer);
        return results;
    }

    async function startReceiver(data) {
        const attempt = connectionAttempt;
        const probes = startupCapabilities || decoderCapabilities();
        startupCapabilities = null;
        const [hfr, qhd, tall, uhd, uhd60, uhd120] = await probes;
        if (attempt !== connectionAttempt || !running) return;
        window.connectReceiver(attempt, data.servers || [], true, hfr || uhd120, true, uhd || uhd60 || uhd120,
            qhd || tall, uhd60 || uhd120, true, tall, data.playAudio, uhd120);
    }

    document.addEventListener('DOMContentLoaded', () => {
        // Run driver queries in parallel with the initial directory lookup.
        if (!running) startupCapabilities = decoderCapabilities();
        document.documentElement.classList.add('windows-controller');
        document.querySelector('video').addEventListener('pointerdown', event => {
            if (control && event.pointerType === 'mouse') event.currentTarget.focus({ preventScroll: true });
        });
    });

    window.RomateFiles = { state() {}, event() {}, remove() {} };
    const callbacks = {
        sendOffer(sdp) { send('offer', sdp); },
        enableRestart(key) { send('restart-key', key); },
        restartCandidates(round) { send('restart-candidates', '', { round }); },
        sendRestart(round, sdp) { send('restart', sdp, { round }); },
        rememberWindows() {},
        keyboardRequested() {},
        updateDisplays() {},
        switchingDisplay() { send('status', '正在切换显示器…'); },
        updateResolution(mode) { send('resolution', mode); },
        updateQuality(mode, applied) { appliedQuality = rates[applied] || ''; },
        updateVideoSettings(rate, fps, applied, appliedFps, tiers) {
            appliedQuality = rates[applied] || '';
            send('video-settings', rate, { fps, tiers });
        },
        updateTraffic(bytes, relayBytes) { send('traffic', '', { bytes, relayBytes }); },
        privacyState(state) {
            privacy = state;
            send('privacy', state);
        },
        updateVideo(frames, width, height, path, protocol, rtt, fps) {
            if (frames <= 0) return;
            const route = path === 'relay' ? '中继' : path === 'direct' ? '直连' : '';
            const transport = route && ['udp', 'tcp', 'tls'].includes(protocol) ? ' ' + protocol.toUpperCase() : '';
            send('video', [control ? '键鼠控制' : '仅观看', width + '×' + height, appliedQuality,
                fps >= 0 ? fps + ' FPS' : '', route + transport, rtt >= 0 ? rtt + ' ms' : '',
                control && privacy === 'on' ? '隐私屏已开启' : ''].filter(Boolean).join(' · '));
        },
        clipboardState(epoch) { send('clipboard', epoch); },
        clipboardSyncFromPeer(epoch, enabled) { send('clipboard-peer', enabled ? '1' : '0', { epoch }); },
        clipboardText(epoch, text) { send('clipboard-text', text, { epoch }); },
        report(state) {
            switch (state) {
                case 'checking': case 'restart-pending': case 'restart-accepted': case 'restart-relay':
                case 'audio-playback': case 'audio-stopped': case 'connected': return;
                case 'audio-enabled': case 'audio-failed': send(state); return;
                case 'control': control = true; return;
                case 'control-paused': control = false; privacy = ''; send('privacy', ''); return;
                case 'recovering': send('recovering'); return;
                case 'audio-ready': send('audio-ready'); return;
                case 'ended': send('ended'); return;
                default: send('ended', '无法建立或维持远程桌面连接。');
            }
        }
    };
    // All receiver callbacks include the originating session ID. Check it
    // before changing local state or attaching the current attempt to a post.
    window.RomateLink = Object.fromEntries(Object.entries(callbacks).map(([name, callback]) =>
        [name, (id, ...args) => {
            if (running && id === connectionAttempt) callback(...args);
        }]));

    web.addEventListener('message', ({ data: { type, data } }) => {
        switch (type) {
            case 'candidates':
                if (!Number.isInteger(data.attempt)) return;
                connectionAttempt = data.attempt;
                running = true;
                control = false;
                privacy = '';
                appliedQuality = '';
                startReceiver(data);
                break;
            case 'answer': window.acceptReceiverAnswer(connectionAttempt, data); break;
            case 'restart-ready': window.armReceiverRestart(connectionAttempt); break;
            case 'network-change': window.receiverPathChanged(connectionAttempt); break;
            case 'restart-candidates': window.createReceiverRestart(connectionAttempt, data.round, data.iceServers || []); break;
            case 'restart-defer': window.deferReceiverRestart(connectionAttempt, data); break;
            case 'restart-disabled': window.deferReceiverRestart(connectionAttempt, data, true); break;
            case 'restart-answer': window.acceptReceiverRestart(connectionAttempt, data.round, data.sdp); break;
            case 'clipboard-preference': window.setReceiverClipboardPreference(connectionAttempt, data); break;
            case 'clipboard-send': window.sendReceiverClipboard(connectionAttempt, data.epoch, data.text); break;
            case 'audio': window.setReceiverAudio(connectionAttempt, data); break;
            case 'privacy':
                if (!window.setReceiverPrivacy(connectionAttempt, data)) send('privacy', privacy);
                break;
            case 'rate': case 'fps': window.setReceiverVideoSetting(connectionAttempt, type, data); break;
            case 'resolution': window.setReceiverResolution(connectionAttempt, data); break;
            case 'stop': ++connectionAttempt; running = false; window.stopReceiver(); break;
        }
    });
})();
