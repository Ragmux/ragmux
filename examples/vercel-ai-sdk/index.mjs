// A chat request and a streamed one through Ragmux with the Vercel AI SDK.
import { createOpenAICompatible } from '@ai-sdk/openai-compatible';
import { generateText, streamText } from 'ai';

const apiKey = process.env.RAGMUX_API_KEY;
if (!apiKey) {
  console.error('RAGMUX_API_KEY is not set (a sk-proj-... or sk-user-... key)');
  process.exit(1);
}

const ragmux = createOpenAICompatible({
  name: 'ragmux',
  baseURL: process.env.RAGMUX_BASE_URL || 'http://localhost:8765/v1',
  apiKey,
});
// On a project with routes this is a route name; otherwise any name works.
const model = ragmux(process.env.RAGMUX_MODEL || 'default');
const prompt = process.argv.slice(2).join(' ') || 'Say hello in one sentence.';

const { text } = await generateText({ model, prompt });
console.log(`generateText: ${text}`);

// streamText reports a failed request through onError instead of throwing.
let streamError;
const stream = streamText({
  model,
  prompt,
  onError: ({ error }) => {
    streamError = error;
  },
});
process.stdout.write('streamText: ');
for await (const delta of stream.textStream) {
  process.stdout.write(delta);
}
process.stdout.write('\n');
if (streamError) {
  throw streamError;
}
