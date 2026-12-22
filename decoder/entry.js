// What the program calls. Built into bundle.js by build.mjs.
import { MessageDecoder } from '@airframes/acars-decoder';

const decoder = new MessageDecoder();

globalThis.decodeMessage = (label, text) => JSON.stringify(decoder.decode({ label, text }));
