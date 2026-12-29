// Independent k6 receiver. Wire tags come from jsr/v1/envelope.proto.
import ws from 'k6/ws';
import encoding from 'k6/encoding';
import { Counter } from 'k6/metrics';

const delivered = new Counter('channel_deliveries');
const count = Number(__ENV.COUNT);
export const options = {
  vus: 1, iterations: 1,
  thresholds: { channel_deliveries: [`count==${count}`] },
};

export default function () {
  ws.connect('ws://127.0.0.1:8081/ws', {}, function (socket) {
    let received = 0;
    socket.on('open', () => socket.sendBinary(encoding.b64decode(__ENV.AUTH)));
    socket.on('binaryMessage', (data) => {
      switch (new Uint8Array(data)[0]) {
        case 0x0a: // AuthOk. Subscribe, then signal readiness via TypingPulse.
          socket.sendBinary(new Uint8Array([0x3a, 3, 0x0a, 1, 102]).buffer);
          socket.sendBinary(new Uint8Array([0x2a, 2, 8, 102]).buffer);
          break;
        case 0x32: break; // TypingBroadcast
        case 0x12: // MessageCreated
          delivered.add(1);
          if (++received === count) socket.close();
          break;
        default: socket.close();
      }
    });
    socket.setTimeout(() => socket.close(), 30000);
  });
}
