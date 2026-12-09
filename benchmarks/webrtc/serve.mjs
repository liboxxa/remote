import { createServer } from 'node:http';
import { readFile } from 'node:fs/promises';

const files = new Map([
    ['/', ['text/html; charset=utf-8', new URL('./index.html', import.meta.url)]],
    ['/probe.js', ['text/javascript; charset=utf-8', new URL('./probe.js', import.meta.url)]],
]);

const host = '127.0.0.1';
const port = Number(process.argv[2] ?? '8765');
if (!Number.isInteger(port) || port < 1024 || port > 65535) {
    throw new RangeError('Use a local port between 1024 and 65535');
}

createServer(async (request, response) => {
    if (request.headers.host !== host + ':' + port) {
        response.writeHead(403).end();
        return;
    }
    if (request.method !== 'GET') {
        response.writeHead(405, { Allow: 'GET' }).end();
        return;
    }
    const file = files.get(request.url);
    if (!file) {
        response.writeHead(404).end();
        return;
    }
    const [type, path] = file;
    try {
        const content = await readFile(path);
        response.writeHead(200, {
            'Content-Type': type,
            'Content-Security-Policy': "default-src 'none'; script-src 'self'; img-src data:",
            'X-Content-Type-Options': 'nosniff',
            'Cache-Control': 'no-store',
        }).end(content);
    } catch (error) {
        console.error(error.message);
        response.writeHead(500).end();
    }
}).listen(port, host, () => console.log('Open http://' + host + ':' + port));
