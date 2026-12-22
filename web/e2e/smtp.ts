import * as net from 'net';

// The stack's inbound SMTP port. Mail injected here takes the same path real
// mail does — the inbound listener, greylisting, delivery — without a browser
// in the loop, which is what the suites that only need mail to arrive want.
const HOST = '127.0.0.1';
const SMTP_PORT = Number(process.env.E2E_SMTP_PORT ?? 1025);

// injectMail delivers a plain message to a local recipient over the inbound
// SMTP port. The sender defaults to the suite's standard one; a spec that
// needs distinguishable senders — the mail sort suite does — passes its own,
// as a bare address or a "Name <address>" pair.
export function injectMail(
  to: string,
  subject: string,
  from = 'e2e-sender@example.com',
): Promise<void> {
  const message = [
    `From: ${from}`,
    `To: ${to}`,
    `Subject: ${subject}`,
    `Date: ${new Date().toUTCString()}`,
    'Content-Type: text/plain; charset="utf-8"',
    '',
    `Body of ${subject}.`,
    '',
  ].join('\r\n');

  // The envelope sender follows the header sender, so an injected test message
  // is not attributed to the suite's default address in the envelope too.
  const envelope = from.match(/<([^>]+)>/)?.[1] ?? from.trim();

  // The dialogue is a sequence of writes, each prompted by the previous reply.
  const steps = [
    () => 'EHLO e2e\r\n',
    () => `MAIL FROM:<${envelope}>\r\n`,
    () => `RCPT TO:<${to}>\r\n`,
    () => 'DATA\r\n',
    () => `${message}.\r\n`,
    () => 'QUIT\r\n',
  ];

  return new Promise((resolve, reject) => {
    const socket = net.connect(SMTP_PORT, HOST);
    let buffer = '';
    let step = 0;
    let done = false;

    const finish = (error?: Error) => {
      if (done) return;
      done = true;
      socket.destroy();
      if (error) {
        reject(error);
        return;
      }
      resolve();
    };

    socket.on('connect', () => socket.setNoDelay(true));

    socket.on('data', (chunk: Buffer) => {
      buffer += chunk.toString('utf8');
      for (;;) {
        const end = buffer.indexOf('\r\n');
        if (end < 0) return;
        const line = buffer.slice(0, end);
        buffer = buffer.slice(end + 2);

        // Multi-line replies use "-" after the code; only the final line uses
        // " " and marks the reply complete.
        if (!/^\d{3} /.test(line)) {
          continue;
        }

        const code = Number(line.slice(0, 3));
        if (code >= 400) {
          finish(new Error(`SMTP rejected: ${line}`));
          return;
        }

        if (step >= steps.length) {
          finish();
          return;
        }
        socket.write(steps[step++]());
      }
    });

    socket.on('error', (error) => finish(error));
    socket.on('close', () => finish());
    socket.setTimeout(10_000, () => finish(new Error('SMTP injection timed out')));
  });
}