const button = document.querySelector('#start');
const status = document.querySelector('#status');
const report = document.querySelector('#report');
const video = document.querySelector('video');

async function waitFor(read, deadline, description) {
    while (performance.now() < deadline) {
        const value = await read();
        if (value) {
            return value;
        }
        await new Promise(resolve => setTimeout(resolve, 30));
    }
    throw new Error(description + '超时');
}

function testPattern() {
    const canvas = document.createElement('canvas');
    canvas.width = 320;
    canvas.height = 180;
    const context = canvas.getContext('2d');
    let frame = 0;
    function draw() {
        context.fillStyle = '#142131';
        context.fillRect(0, 0, canvas.width, canvas.height);
        context.fillStyle = '#68d8b9';
        context.fillRect(frame * 7 % 272, 0, 48, 180);
        frame += 1;
    }
    draw();
    const stream = canvas.captureStream(30);
    const interval = setInterval(draw, 1000 / 30);
    return {
        stream,
        stop() {
            clearInterval(interval);
            stream.getTracks().forEach(track => track.stop());
        },
    };
}

async function negotiate(sender, receiver, deadline) {
    await sender.setLocalDescription(await sender.createOffer());
    await waitFor(() => sender.iceGatheringState === 'complete', deadline, '主控 ICE 候选收集');
    await receiver.setRemoteDescription(sender.localDescription);
    await receiver.setLocalDescription(await receiver.createAnswer());
    await waitFor(() => receiver.iceGatheringState === 'complete', deadline, '接收 ICE 候选收集');
    await sender.setRemoteDescription(receiver.localDescription);
}

async function runProbe(requireH264) {
    const start = performance.now();
    const deadline = start + 15_000;
    const sender = new RTCPeerConnection({ iceServers: [] });
    const receiver = new RTCPeerConnection({ iceServers: [] });
    const pattern = testPattern();
    try {
        receiver.ontrack = event => {
            video.srcObject = event.streams[0];
        };
        receiver.ondatachannel = event => {
            const remoteChannel = event.channel;
            remoteChannel.onmessage = message => remoteChannel.send(message.data);
        };
        const channel = sender.createDataChannel('diagnostic');
        const transceiver = sender.addTransceiver(pattern.stream.getVideoTracks()[0], {
            direction: 'sendonly',
            streams: [pattern.stream],
        });
        if (requireH264) {
            const codecs = RTCRtpSender.getCapabilities('video').codecs
                .filter(codec => codec.mimeType.toLowerCase() === 'video/h264');
            if (!codecs.length) {
                throw new Error('此浏览器未公开 WebRTC H.264 编码能力');
            }
            transceiver.setCodecPreferences(codecs);
        }
        await negotiate(sender, receiver, deadline);
        await waitFor(() => channel.readyState === 'open', deadline, '数据通道连接');
        const connectedAt = performance.now();

        const nonce = crypto.randomUUID();
        let echo;
        channel.onmessage = event => {
            if (event.data === nonce) {
                echo = performance.now();
            }
        };
        const sentAt = performance.now();
        channel.send(nonce);
        await waitFor(() => echo !== undefined, deadline, '数据通道回显');

        return await waitFor(async () => {
            const stats = await receiver.getStats();
            const inbound = [...stats.values()].find(item =>
                item.type === 'inbound-rtp' && item.kind === 'video' && item.framesDecoded >= 15);
            const transport = [...stats.values()].find(item =>
                item.type === 'transport' && item.dtlsState === 'connected' && item.selectedCandidatePairId);
            const pair = stats.get(transport?.selectedCandidatePairId);
            if (!inbound || !pair || video.videoWidth !== 320 || video.videoHeight !== 180) {
                return null;
            }
            const codec = stats.get(inbound.codecId)?.mimeType;
            if (requireH264 && codec?.toLowerCase() !== 'video/h264') {
                throw new Error('实际协商的编解码器不是 H.264');
            }
            return {
                codec,
                size: video.videoWidth + 'x' + video.videoHeight,
                framesDecoded: inbound.framesDecoded,
                mediaBytesReceived: inbound.bytesReceived,
                packetsLost: inbound.packetsLost,
                localCandidate: stats.get(pair.localCandidateId)?.candidateType,
                remoteCandidate: stats.get(pair.remoteCandidateId)?.candidateType,
                protocol: stats.get(pair.localCandidateId)?.protocol,
                channelSetupMs: Math.round(connectedAt - start),
                echoRttMs: Number((echo - sentAt).toFixed(2)),
            };
        }, deadline, '实时媒体解码');
    } finally {
        sender.close();
        receiver.close();
        pattern.stop();
        video.srcObject = null;
    }
}

button.addEventListener('click', async () => {
    button.disabled = true;
    status.textContent = '正在验证…';
    report.textContent = '';
    try {
        report.textContent = JSON.stringify(await runProbe(document.querySelector('#h264').checked), null, 2);
        status.textContent = '验证通过';
    } catch (error) {
        status.textContent = '验证失败';
        report.textContent = error.message;
    } finally {
        button.disabled = false;
    }
});
