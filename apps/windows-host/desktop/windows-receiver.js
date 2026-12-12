(() => {
    const web = window.chrome.webview;
    const send = (type, value = '', fields = {}) => web.postMessage({ type, value, ...fields });
    let appliedQuality = '';
    let control = false;
    let running = false;
    const rates = ['流畅', '均衡', '清晰', '超清', '高清'];

    let connectionAttempt = 0;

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

    async function startReceiver(data) {
        const attempt = ++connectionAttempt;
        // One driver query can hang. Keep the other results within the same startup budget.
        let timer;
        const timeout = new Promise(resolve => { timer = setTimeout(() => resolve(false), 1500); });
        const probe = (...args) => Promise.race([canDecode(...args), timeout]);
        const [hfr, qhd, tall, uhd, uhd60, uhd120] = await Promise.all([
            probe(1920, 1080, 120, '33', 26000000), probe(2560, 1440, 60, '33', 32000000),
            probe(2560, 1600, 60, '33', 32000000), probe(3840, 2160, 30, '33', 36000000),
            probe(3840, 2160, 60, '34', 50000000), probe(3840, 2160, 120, '3C', 80000000)
        ]);
        clearTimeout(timer);
        if (attempt !== connectionAttempt || !running) return;
        window.connectReceiver(1, data.servers || [], true, hfr || uhd120, true, uhd || uhd60 || uhd120,
            qhd || tall, uhd60 || uhd120, true, tall, data.playAudio, uhd120);
    }

    document.addEventListener('DOMContentLoaded', () => {
        document.documentElement.classList.add('windows-controller');
        document.querySelector('video').addEventListener('pointerdown', event => {
            if (control && event.pointerType === 'mouse') event.currentTarget.focus({ preventScroll: true });
        });
    });

    window.RomateFiles = { state() {}, event() {}, remove() {} };
    window.RomateLink = {
        sendOffer(_, sdp) { send('offer', sdp); },
        enableRestart(_, key) { send('restart-key', key); },
        restartCandidates(_, round) { send('restart-candidates', '', { round }); },
        sendRestart(_, round, sdp) { send('restart', sdp, { round }); },
        rememberWindows() {},
        keyboardRequested() {},
        updateDisplays() {},
        switchingDisplay() { send('status', '正在切换显示器…'); },
        updateResolution(_, mode) { send('resolution', mode); },
        updateQuality(_, mode, applied) { appliedQuality = rates[applied] || ''; },
        updateVideoSettings(_, rate, fps, applied, appliedFps, tiers) {
            appliedQuality = rates[applied] || '';
            send('video-settings', rate, { fps, tiers });
        },
        updateTraffic(_, bytes, relayBytes) { if (running) send('traffic', '', { bytes, relayBytes }); },
        updateVideo(_, frames, width, height, path, protocol, rtt, fps) {
            if (!running || frames <= 0) return;
            const route = path === 'relay' ? '中继' : path === 'direct' ? '直连' : '';
            const transport = route && ['udp', 'tcp', 'tls'].includes(protocol) ? ' ' + protocol.toUpperCase() : '';
            send('video', [control ? '键鼠控制' : '仅观看', width + '×' + height, appliedQuality,
                fps >= 0 ? fps + ' FPS' : '', route + transport, rtt >= 0 ? rtt + ' ms' : ''].filter(Boolean).join(' · '));
        },
        clipboardState(_, epoch) { send('clipboard', epoch); },
        clipboardSyncFromPeer(_, epoch, enabled) { send('clipboard-peer', enabled ? '1' : '0', { epoch }); },
        clipboardText(_, epoch, text) { send('clipboard-text', text, { epoch }); },
        report(_, state) {
            if (!running) return;
            switch (state) {
                case 'checking': case 'restart-pending': case 'restart-accepted': case 'restart-relay':
                case 'audio-playback': case 'audio-stopped': case 'connected': return;
                case 'audio-enabled': case 'audio-failed': send(state); return;
                case 'control': control = true; return;
                case 'control-paused': control = false; return;
                case 'recovering': send('recovering'); return;
                case 'audio-ready': send('audio-ready'); return;
                case 'ended': send('ended'); return;
                default: send('ended', '无法建立或维持远程桌面连接。');
            }
        }
    };

    web.addEventListener('message', ({ data: { type, data } }) => {
        switch (type) {
            case 'candidates':
                running = true;
                control = false;
                appliedQuality = '';
                startReceiver(data);
                break;
            case 'answer': window.acceptReceiverAnswer(1, data); break;
            case 'restart-ready': window.armReceiverRestart(1); break;
            case 'restart-candidates': window.createReceiverRestart(1, data.round, data.iceServers || []); break;
            case 'restart-defer': window.deferReceiverRestart(1, data); break;
            case 'restart-answer': window.acceptReceiverRestart(1, data.round, data.sdp); break;
            case 'clipboard-preference': window.setReceiverClipboardPreference(1, data); break;
            case 'clipboard-send': window.sendReceiverClipboard(1, data.epoch, data.text); break;
            case 'audio': window.setReceiverAudio(1, data); break;
            case 'rate': case 'fps': window.setReceiverVideoSetting(1, type, data); break;
            case 'resolution': window.setReceiverResolution(1, data); break;
            case 'stop': ++connectionAttempt; running = false; window.stopReceiver(); break;
        }
    });
})();
