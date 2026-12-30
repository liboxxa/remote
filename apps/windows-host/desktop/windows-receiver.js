(() => {
    const web = window.chrome.webview;
    const send = (type, value = '', fields = {}) => web.postMessage({ type, value, attempt: connectionAttempt, ...fields });
    let appliedQuality = '';
    let control = false;
    let localControl = true;
    let changingDisplay = false;
    let privacy = '';
    let running = false;
    let localKeys = new Map();
    const rates = ['流畅', '均衡', '清晰', '超清', '高清'];

    let connectionAttempt = 0;
    let startupCapabilities;

    async function canDecode(width, height, fps, level, bitrate, codec = 'avc') {
        try {
            const contentType = codec === 'av1' ? 'video/mp4; codecs="av01.0.' + level + 'M.08"' :
                codec === 'hevc' ? 'video/mp4; codecs="hvc1.1.6.L' + level + '.B0"' :
                'video/mp4; codecs="avc1.42E0' + level + '"';
            const config = { type: 'file', video: { contentType, width, height, bitrate, framerate: fps } };
            const result = await navigator.mediaCapabilities.decodingInfo(config);
            return result.supported && result.smooth && (codec !== 'hevc' || result.powerEfficient);
        } catch {
            return false;
        }
    }

    async function decoderCapabilities() {
        // One driver query can hang. Keep the other results within the same startup budget.
        let timer;
        const timeout = new Promise(resolve => { timer = setTimeout(() => resolve(false), 1500); });
        const probe = (...args) => Promise.race([canDecode(...args), timeout]);
        let hasHEVC = false;
        try {
            hasHEVC = RTCRtpReceiver.getCapabilities('video')?.codecs.some(c => c.mimeType.toLowerCase() === 'video/h265');
        } catch { /* Older receivers keep H.264. */ }
        const results = await Promise.all([
            probe(1920, 1080, 120, '33', 26000000), probe(2560, 1440, 60, '33', 32000000),
            probe(2560, 1600, 60, '33', 32000000), probe(3840, 2160, 30, '33', 36000000),
            probe(3840, 2160, 60, '34', 50000000), probe(3840, 2160, 120, '3C', 80000000),
            probe(2560, 1440, 120, '34', 48000000), probe(2560, 1600, 120, '34', 48000000),
            probe(1920, 1080, 144, '34', 26000000), probe(2560, 1440, 144, '34', 48000000),
            probe(2560, 1600, 144, '3C', 48000000), probe(3840, 2160, 144, '3D', 80000000),
            probe(3840, 2160, 30, '33', 240000000),
            probe(1920, 1080, 60, '09', 16000000, 'av1'), probe(3840, 2160, 60, '14', 50000000, 'av1'),
            hasHEVC && probe(1920, 1080, 60, '123', 16000000, 'hevc'),
            hasHEVC && probe(3840, 2160, 60, '153', 40000000, 'hevc')
        ]);
        clearTimeout(timer);
        return results;
    }

    async function startReceiver(data) {
        const attempt = connectionAttempt;
        if (data.phone === true) {
            localControl = false;
            await window.watchPhone(attempt, data.servers || []);
            return;
        }
        const probes = startupCapabilities || decoderCapabilities();
        startupCapabilities = null;
        const [hfr, qhd, tall, uhd, uhd60, uhd120, quad120, tall120, full144, quad144, tall144, ultra144,
            wide, av1, av1Large, hevc, hevcLarge] = await probes;
        if (attempt !== connectionAttempt || !running) return;
        const quadHeight = hfr && qhd && quad120 ? (tall && tall120 ? 1600 : 1440) : 0;
        const highRate = data.refresh144 === true && full144 && hfr ? {
            full: true, quad: quadHeight && quad144 ? (quadHeight === 1600 && tall144 ? 1600 : 1440) : 0,
            ultra: uhd120 && ultra144
        } : {};
        highRate.wide = !!wide;
        highRate.av1 = av1 ? (av1Large ? 14 : 9) : 0;
        highRate.hevc = hevc ? (hevcLarge ? 153 : 123) : 0;
        window.connectReceiver(attempt, data.servers || [], true, hfr || uhd120, true, uhd || uhd60 || uhd120,
            qhd || tall, uhd60 || uhd120, true, tall, data.playAudio, uhd120, false, quadHeight, highRate);
    }

    document.addEventListener('DOMContentLoaded', () => {
        // Run driver queries in parallel with the initial directory lookup.
        if (!running) startupCapabilities = decoderCapabilities();
        document.documentElement.classList.add('windows-controller');
        document.querySelector('#desktop').addEventListener('pointerdown', event => {
            if (control && localControl && event.pointerType === 'mouse') event.currentTarget.focus({ preventScroll: true });
        });
    });
    document.addEventListener('keydown', event => {
        if (!running || event.metaKey || event.isComposing || event.getModifierState('AltGraph')) return;
        const chord = (event.ctrlKey ? 'Ctrl+' : '') + (event.altKey ? 'Alt+' : '') +
            (event.shiftKey ? 'Shift+' : '') + event.code;
        const action = localKeys.get(chord);
        if (!action || (action.endsWith('-screen') && session?.displays?.length < 2)) return;
        event.preventDefault();
        event.stopImmediatePropagation();
        if (!event.repeat) {
            window.releaseReceiverInput(connectionAttempt);
            send('controller-key', chord);
        }
    }, true);

    function qualityDetails(stats) {
        if (!stats) return '';
        function value(name, unit, precision = 0) {
            const number = stats?.[name];
            return Number.isFinite(number) && number >= 0 && number < 1000000 ? number.toFixed(precision) + unit : '—';
        }
        const codec = ['H.264', 'AV1', 'H.265'].includes(stats?.codec) ? '  ' + stats.codec : '';
        const startup = Number.isFinite(stats?.firstFrameMs) ? '\n应答至首帧回调  ' + value('firstFrameMs', ' ms') : '';
        const clicks = Number.isInteger(stats?.clickAcks) && stats.clickAcks > 0 && stats.clickAcks <= 128
            ? '\n点击至光标回报（近 30 秒，' + stats.clickAcks + ' 次）\nP50 / P95  ' +
                value('clickP50', '') + ' / ' + value('clickP95', ' ms') + '，不含画面' : '';
        const attempts = stats?.pictureAttempts, matched = stats?.pictureAcks, exact = stats?.pictureExact;
        let pictures = '';
        if (Number.isInteger(attempts) && attempts > 0 && attempts <= 128 &&
            Number.isInteger(matched) && matched >= 0 && matched <= attempts &&
            Number.isInteger(exact) && exact >= 0 && exact <= matched) {
            pictures = '\n点击发送至后续画面（近 30 秒）\n匹配帧回调  ' + matched + ' / ' + attempts;
            if (matched) pictures += '，其中首帧 ' + exact + '\nP50 / P95 / P99  ' + value('pictureP50', '') + ' / ' +
                value('pictureP95', '') + ' / ' + value('pictureP99', ' ms');
        }
        const requested = rates[stats.rateRequest];
        const applied = rates[stats.rateApplied];
        const compatible = stats.videoPolicy === 'h264' ? '\n视频协商  H.264 兼容模式' :
            stats.videoPolicy === 'native' ? '\n视频协商  WebView2 默认参数' : '';
        const quality = requested && applied && requested !== applied ? '\n所选 ' + requested + '，当前 ' + applied : '';
        const cadence = stats.fpsRequest > 0 && stats.fpsRequest !== stats.fpsApplied ?
            '\n帧率设置 ' + value('fpsRequest', '') + '，编码档位 ' + value('fpsApplied', ' FPS') : '';
        const rescue = stats.rescue === 1 ? '\n停帧保护中，稳定后逐步恢复' :
            stats.rescue === 2 ? '\n解码保护中，暂降帧率' : '';
        const ceiling = (stats.constrained ? '\n弱网保护中，主机临时降档，已保留你的设置' : '') +
            (stats.budgetKbps > 0 ? '\n主机网络预算  ' + value('budgetKbps', ' Kbps') : '');
        return '视频' + codec + '  ' + value('videoKbps', ' Kbps') + '     丢包  ' + value('lossPercent', '%', 1) +
            '\n抖动  ' + value('jitterMs', ' ms') + '     缓冲  ' + value('bufferMs', ' ms') +
            '\n解码  ' + value('decodeMs', ' ms', 1) + '     重传请求  ' + value('nacksPerSecond', ' 次/秒', 1) +
            compatible + quality + cadence + rescue + ceiling + startup + clicks + pictures;
    }

    // Files never expose a local path or a generic filesystem API to the page.
    // Only one 16 KB block of the explicitly selected transfer can be pending.
    let fileEpoch = '', acceptedFile = '', fileSequence = 0, pendingBlock;
    function releaseBlock(value = false) {
        const request = pendingBlock;
        pendingBlock = null;
        if (request) request.resolve(value);
    }
    function fileBlock(id, file, operation, payload) {
        if (!running || id !== connectionAttempt || !fileEpoch || pendingBlock) return false;
        return new Promise(resolve => {
            const sequence = ++fileSequence;
            pendingBlock = { file, sequence, resolve };
            send('file-block', operation, { file, epoch: fileEpoch, sequence, payload });
        });
    }
    window.RomateFiles = {
        state(id, epoch, limit) {
            if (!running || id !== connectionAttempt || epoch === fileEpoch) return;
            releaseBlock();
            acceptedFile = '';
            fileEpoch = epoch;
            send('file-state', epoch, { limit });
        },
        event(id, epoch, kind, file, name, size, offset) {
            if (!running || id !== connectionAttempt || epoch !== fileEpoch) return;
            send('file-event', kind, { epoch, file, name, size, offset });
            if (kind === 'received') window.receiverFileCommand(id, { op: 'saved', id: file, epoch });
        },
        begin(id, file) { return running && id === connectionAttempt && file === acceptedFile && !!fileEpoch; },
        read(id, file, size) { return fileBlock(id, file, 'read', size); },
        write(id, file, block) { return fileBlock(id, file, 'write', block); },
        verify(id, file, digest) { return fileBlock(id, file, 'verify', digest); },
        remove(id, file) {
            if (id !== connectionAttempt) return;
            if (file === acceptedFile) acceptedFile = '';
            if (file === pendingBlock?.file) releaseBlock();
        }
    };
    const callbacks = {
        sendOffer(sdp) { send('offer', sdp); },
        enableRestart(key) { send('restart-key', key); },
        restartCandidates(round) { send('restart-candidates', '', { round }); },
        sendRestart(round, sdp) { send('restart', sdp, { round }); },
        routeOptions(options) { send('routes', options); },
        rememberWindows() {},
        keyboardRequested() {},
        updateDisplays(active, rows) {
            changingDisplay = false;
            send('displays', active, { rows });
        },
        switchingDisplay() {
            changingDisplay = true;
            send('display-pending');
        },
        previewState(enabled) { send('preview-ready', enabled ? '1' : '0'); },
        previewFrame(name, token, payload) { send('preview-image', name, { token, payload }); },
        updateResolution(mode) { send('resolution', mode); },
        updateColor(value) { send('color', value); },
        updateAV1(value) { send('av1', value); },
        updateHEVC(value) { send('hevc', value); },
        updateLimit(kbps, maximum) { send('video-limit', String(kbps), { maximum }); },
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
        updateVideo(frames, width, height, path, protocol, rtt, fps, detail) {
            if (frames <= 0 || changingDisplay) return;
            let stats;
            if (typeof detail === 'string' && detail.length <= 4096) {
                try { stats = JSON.parse(detail); } catch { /* Video remains usable without statistics. */ }
            }
            const check = stats?.probe;
            const route = path === 'relay' ? '中继' : path === 'direct' ? '直连' : '';
            const transport = route && ['udp', 'tcp', 'tls'].includes(protocol) ? ' ' + protocol.toUpperCase() : '';
            send('video', [control && localControl ? '键鼠控制' : '仅观看', width + '×' + height, appliedQuality,
                fps >= 0 ? fps + ' FPS' : '', route + transport, rtt >= 0 ? rtt + ' ms' : '',
                control && privacy === 'on' ? '隐私屏已开启' : ''].filter(Boolean).join(' · '),
                { details: qualityDetails(stats), path, protocol, rtt,
                    probe: check?.state, checks: check?.tries, mapped: check?.mapped, succeeded: check?.succeeded,
                    rescue: stats?.rescue, constrained: stats?.constrained, budget: stats?.budgetKbps,
                    requested: Number(stats?.rateRequest), applied: stats?.rateApplied,
                    buffer: Math.round(stats?.bufferMs), loss: Math.round(stats?.lossPercent * 10) });
        },
        clipboardState(epoch) { send('clipboard', epoch); },
        clipboardSyncFromPeer(epoch, enabled) { send('clipboard-peer', enabled ? '1' : '0', { epoch }); },
        clipboardText(epoch, text) { send('clipboard-text', text, { epoch }); },
        report(state) {
            switch (state) {
                case 'checking': case 'restart-pending': case 'restart-accepted': case 'restart-relay':
                case 'audio-playback': case 'audio-stopped': case 'connected': return;
                case 'audio-enabled': case 'audio-failed': case 'audio-revoked': send(state); return;
                case 'shortcuts': send(state); return;
                case 'route-unavailable': send('route-unavailable'); return;
                case 'control': control = true; send('control', '1'); return;
                case 'control-paused': control = false; privacy = ''; send('control', '0'); send('privacy', ''); return;
                case 'route-changing': control = false; privacy = ''; send('recovering', 'handoff'); return;
                case 'recovering': send('recovering'); return;
                case 'audio-ready': send('audio-ready'); return;
                case 'video-incompatible': send('ended', '本机无法设置视频接收参数，请更新 WebView2 后重试。'); return;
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
            case 'controller-keys':
                localKeys = new Map(Object.entries(data));
                break;
            case 'candidates':
                if (!Number.isInteger(data.attempt)) return;
                releaseBlock();
                fileEpoch = acceptedFile = '';
                connectionAttempt = data.attempt;
                running = true;
                control = false;
                localControl = true;
                changingDisplay = false;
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
            case 'route':
                if (!running || !window.requestReceiverRoute(connectionAttempt, data)) send('route-unavailable');
                break;
            case 'file-command': {
                if (!running || data.attempt !== connectionAttempt || !fileEpoch || data.epoch !== fileEpoch) return;
                const { attempt, ...command } = data;
                if (command.op === 'accept') acceptedFile = data.id;
                if (!window.receiverFileCommand(attempt, command)) {
                    acceptedFile = '';
                    send('file-event', 'error', { epoch: fileEpoch, file: data.id });
                }
                break;
            }
            case 'file-result':
                if (running && data.attempt === connectionAttempt && data.epoch === fileEpoch &&
                    pendingBlock?.file === data.file && pendingBlock.sequence === data.sequence) releaseBlock(data.result);
                break;
            case 'clipboard-preference': window.setReceiverClipboardPreference(connectionAttempt, data); break;
            case 'clipboard-send': window.sendReceiverClipboard(connectionAttempt, data.epoch, data.text); break;
            case 'audio': window.setReceiverAudio(connectionAttempt, data); break;
            case 'display':
                if (!window.selectReceiverDisplay(connectionAttempt, data)) send('display-unavailable');
                break;
            case 'preview':
                if (running && data.attempt === connectionAttempt)
                    window.requestReceiverPreview(connectionAttempt, data.name, data.token);
                break;
            case 'color':
                if (!running || !window.setReceiverColor(connectionAttempt, data)) send('color-unavailable');
                break;
            case 'av1':
                if (!running || !window.setReceiverAV1(connectionAttempt, data)) send('av1-unavailable');
                break;
            case 'hevc':
                if (!running || !window.setReceiverHEVC(connectionAttempt, data)) send('hevc-unavailable');
                break;
            case 'release': window.releaseReceiverInput(connectionAttempt); break;
            case 'local-control':
                if (typeof data !== 'boolean') return;
                localControl = data;
                window.setReceiverLocalControl(connectionAttempt, data, false);
                break;
            case 'shortcut':
                if (control && localControl && !changingDisplay && ['desktop', 'windows'].includes(data))
                    window.receiverInputTool(connectionAttempt, data);
                break;
            case 'privacy':
                if (!window.setReceiverPrivacy(connectionAttempt, data)) send('privacy', privacy);
                break;
            case 'rate': case 'fps': window.setReceiverVideoSetting(connectionAttempt, type, data); break;
            case 'resolution': window.setReceiverResolution(connectionAttempt, data); break;
            case 'video-limit':
                if (!window.setReceiverLimit(connectionAttempt, data)) send('limit-error');
                break;
            case 'stop':
                ++connectionAttempt;
                running = false;
                fileEpoch = acceptedFile = '';
                releaseBlock();
                window.stopReceiver();
                break;
        }
    });
})();
