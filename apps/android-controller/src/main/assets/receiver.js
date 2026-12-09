const screenVideo = document.querySelector('video');
let session;

window.stopReceiver = function () {
    const previous = session;
    session = null;
    if (previous) {
        previous.input.close();
        clearInterval(previous.metrics);
        clearInterval(previous.monitor);
        if (previous.control.readyState === 'open') {
            // 允许可靠通道发送停止消息。视频立即从页面移除。
            sendSession(previous.control, 'stop');
            setTimeout(() => previous.peer.close(), 100);
        } else {
            previous.peer.close();
        }
    }
    screenVideo.srcObject = null;
};

function localOffer(peer, deadlineMs) {
    if (peer.iceGatheringState === 'complete') {
        return Promise.resolve(peer.localDescription);
    }
    return new Promise((resolve, reject) => {
        function cleanup() {
            clearTimeout(timer);
            peer.removeEventListener('icegatheringstatechange', gathered);
        }
        function gathered() {
            if (peer.iceGatheringState === 'complete') {
                cleanup();
                resolve(peer.localDescription);
            }
        }
        const timer = setTimeout(() => {
            cleanup();
            reject(new Error('网络候选地址收集超时'));
        }, deadlineMs);
        peer.addEventListener('icegatheringstatechange', gathered);
        gathered();
    });
}

async function reportStats(receiver) {
    if (session !== receiver) {
        return;
    }
    try {
        const stats = await receiver.peer.getStats();
        const reports = [...stats.values()];
        const inbound = reports.find(report =>
            report.type === 'inbound-rtp' && report.kind === 'video' &&
            report.framesDecoded > 0);
        if (inbound && session === receiver && screenVideo.videoWidth && screenVideo.videoHeight) {
            if (receiver.recovering) {
                if (receiver.resumeFrames === null) {
                    receiver.resumeFrames = inbound.framesDecoded;
                    return;
                }
                if (receiver.peer.connectionState !== 'connected' ||
                    receiver.lastProbe < receiver.recovering ||
                    performance.now() - receiver.lastProbe > 3200 ||
                    inbound.framesDecoded <= receiver.resumeFrames) return;
                receiver.recovering = 0;
                RomateLink.report(receiver.id, 'connected');
                receiver.input.transport(true);
            } else if (receiver.peer.connectionState !== 'connected') {
                return;
            }
            const transport = stats.get(inbound.transportId) ?? reports.find(report =>
                report.type === 'transport' && report.dtlsState === 'connected' &&
                report.selectedCandidatePairId);
            const pair = stats.get(transport?.selectedCandidatePairId);
            const local = stats.get(pair?.localCandidateId)?.candidateType;
            const remote = stats.get(pair?.remoteCandidateId)?.candidateType;
            const path = local === 'relay' || remote === 'relay' ? 'relay' : (local && remote ? 'direct' : '');
            const rtt = pair?.currentRoundTripTime;
            RomateLink.updateVideo(receiver.id, inbound.framesDecoded,
                screenVideo.videoWidth, screenVideo.videoHeight, path,
                Number.isFinite(rtt) && rtt >= 0 ? Math.round(rtt * 1000) : -1);
        }
    } catch {
        // 统计读取可与关闭并发，连接状态负责发送断开事件。
    }
}

function sendSession(channel, value) {
    if (channel.readyState !== 'open' || channel.bufferedAmount > 256) return;
    try {
        channel.send(value);
    } catch {
        // SCTP 关闭和恢复时限负责结束会话。
    }
}

function holdReceiver(receiver) {
    if (receiver.recovering) return;
    receiver.recovering = performance.now();
    receiver.resumeFrames = null;
    receiver.input.transport(false);
    RomateLink.report(receiver.id, 'recovering');
    sendSession(receiver.pulse, 'pause');
}

window.connectReceiver = async function (id, iceServers = []) {
    window.stopReceiver();
    try {
        const peer = new RTCPeerConnection({ iceServers });
        const control = peer.createDataChannel('romate-session/1');
        const pulse = peer.createDataChannel('romate-health/1', { ordered: false, maxRetransmits: 0 });
        const input = openDesktopInput(peer, () => RomateLink.report(id, 'control'),
            () => RomateLink.report(id, 'control-paused'),
            () => RomateLink.report(id, 'ended'));
        const receiver = {
            id, peer, control, pulse, input, metrics: null, monitor: null,
            supported: false, lastProbe: 0, recovering: 0, resumeFrames: null
        };
        session = receiver;
        control.onopen = () => sendSession(control, 'recover/1');
        control.onclose = () => {
            if (session === receiver) RomateLink.report(id, 'ended');
        };
        control.onmessage = ({ data }) => {
            if (session !== receiver || typeof data !== 'string') return;
            if (data === 'recover/1') {
                receiver.supported = true;
                receiver.lastProbe = performance.now();
            }
        };
        pulse.onmessage = ({ data }) => {
            if (session === receiver && receiver.supported &&
                typeof data === 'string' && /^probe\/[a-f0-9]{1,16}$/.test(data)) {
                receiver.lastProbe = performance.now();
                sendSession(pulse, data);
            }
        };
        receiver.monitor = setInterval(() => {
            if (!receiver.supported || session !== receiver) return;
            const now = performance.now();
            if (receiver.recovering && now - receiver.recovering >= 20000) {
                RomateLink.report(id, 'recovery-expired');
            } else if (now - receiver.lastProbe > 3200) {
                holdReceiver(receiver);
            }
        }, 500);
        const transceiver = peer.addTransceiver('video', { direction: 'recvonly' });
        const h264 = RTCRtpReceiver.getCapabilities('video')?.codecs.filter(codec =>
            codec.mimeType.toLowerCase() === 'video/h264' &&
            codec.sdpFmtpLine?.includes('packetization-mode=1'));
        if (!h264?.length) {
            throw new Error('此设备的 WebView 未公开兼容的 H.264 解码能力');
        }
        transceiver.setCodecPreferences(h264);
        peer.ontrack = event => {
            if (session?.id === id) {
                screenVideo.srcObject = new MediaStream([event.track]);
            }
        };
        peer.onconnectionstatechange = () => {
            if (session?.id !== id) {
                return;
            }
            if (peer.connectionState === 'connected') {
                if (!receiver.recovering) RomateLink.report(id, 'connected');
                if (!receiver.metrics) receiver.metrics = setInterval(() => reportStats(receiver), 1000);
            } else if (peer.connectionState === 'disconnected' && receiver.supported) {
                holdReceiver(receiver);
            } else if (['disconnected', 'failed', 'closed'].includes(peer.connectionState)) {
                RomateLink.report(id, 'ended');
            }
        };
        await peer.setLocalDescription(await peer.createOffer());
        const offer = await localOffer(peer, iceServers.length ? 15000 : 8000);
        if (session?.id === id) {
            RomateLink.sendOffer(id, offer.sdp);
        }
    } catch (error) {
        if (session?.id === id) {
            window.stopReceiver();
        }
        RomateLink.report(id, error.message);
    }
};

window.acceptReceiverAnswer = async function (id, sdp) {
    if (session?.id !== id) {
        return;
    }
    try {
        await session.peer.setRemoteDescription({ type: 'answer', sdp });
    } catch (error) {
        RomateLink.report(id, error.message);
    }
};
