const screenVideo = document.querySelector('video');
let session;

window.stopReceiver = function () {
    const previous = session;
    session = null;
    if (previous) {
        previous.input.close();
        clearInterval(previous.metrics);
        if (previous.control.readyState === 'open') {
            previous.control.send('stop');
            // 允许可靠通道发送停止消息。视频立即从页面移除。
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
    if (session !== receiver || receiver.peer.connectionState !== 'connected') {
        return;
    }
    try {
        const stats = await receiver.peer.getStats();
        const reports = [...stats.values()];
        const inbound = reports.find(report =>
            report.type === 'inbound-rtp' && report.kind === 'video' &&
            report.framesDecoded > 0);
        if (inbound && session === receiver && screenVideo.videoWidth && screenVideo.videoHeight) {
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

window.connectReceiver = async function (id, iceServers = []) {
    window.stopReceiver();
    try {
        const peer = new RTCPeerConnection({ iceServers });
        const control = peer.createDataChannel('romate-session/1');
        const input = openDesktopInput(peer, () => RomateLink.report(id, 'control'),
            () => RomateLink.report(id, 'ended'));
        const receiver = { id, peer, control, input, metrics: null };
        session = receiver;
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
                RomateLink.report(id, 'connected');
                clearInterval(receiver.metrics);
                receiver.metrics = setInterval(() => reportStats(receiver), 1000);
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
