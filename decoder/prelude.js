// Run before bundle.js: the globals the decoder needs that the engine lacks.
(function (g) {
  if (typeof g.console === 'undefined') {
    var noop = function () {};
    g.console = { log: noop, warn: noop, error: noop, info: noop, debug: noop };
  }
  if (typeof g.atob === 'undefined') {
    var A = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';
    g.atob = function (s) {
      s = String(s).replace(/=+$/, '');
      var out = [], bits = 0, n = 0;
      for (var i = 0; i < s.length; i++) {
        var v = A.indexOf(s.charAt(i));
        if (v < 0) throw new Error('InvalidCharacterError');
        bits = ((bits << 6) | v) & 0xffffff; n += 6;
        if (n >= 8) { n -= 8; out.push(String.fromCharCode((bits >> n) & 255)); }
      }
      return out.join('');
    };
  }
  if (typeof g.TextEncoder === 'undefined') {
    g.TextEncoder = function TextEncoder() {};
    g.TextEncoder.prototype.encode = function (s) {
      var b = [];
      for (var ch of String(s === undefined ? '' : s)) {
        var c = ch.codePointAt(0);
        if (c >= 0xd800 && c <= 0xdfff) c = 0xfffd;
        if (c < 0x80) b.push(c);
        else if (c < 0x800) b.push(0xc0 | c >> 6, 0x80 | c & 63);
        else if (c < 0x10000) b.push(0xe0 | c >> 12, 0x80 | c >> 6 & 63, 0x80 | c & 63);
        else b.push(0xf0 | c >> 18, 0x80 | c >> 12 & 63, 0x80 | c >> 6 & 63, 0x80 | c & 63);
      }
      return new Uint8Array(b);
    };
  }
  if (typeof g.TextDecoder === 'undefined') {
    // UTF-8 with U+FFFD for bad bytes, BOM stripped, as the web TextDecoder does.
    g.TextDecoder = function TextDecoder() {};
    g.TextDecoder.prototype.decode = function (u) {
      if (u === undefined) return '';
      var out = [], i = 0, n = u.length;
      if (n >= 3 && u[0] === 0xef && u[1] === 0xbb && u[2] === 0xbf) i = 3;
      while (i < n) {
        var c = u[i++], need = 0, lo = 0x80, hi = 0xbf;
        if (c < 0x80) { out.push(String.fromCharCode(c)); continue; }
        if (c >= 0xc2 && c <= 0xdf) { need = 1; c &= 31; }
        else if (c >= 0xe0 && c <= 0xef) { need = 2; if (c === 0xe0) lo = 0xa0; if (c === 0xed) hi = 0x9f; c &= 15; }
        else if (c >= 0xf0 && c <= 0xf4) { need = 3; if (c === 0xf0) lo = 0x90; if (c === 0xf4) hi = 0x8f; c &= 7; }
        else { out.push('\ufffd'); continue; }
        var ok = true;
        while (need--) {
          if (i >= n || u[i] < lo || u[i] > hi) { ok = false; break; }
          c = (c << 6) | (u[i++] & 63); lo = 0x80; hi = 0xbf;
        }
        out.push(ok ? String.fromCodePoint(c) : '\ufffd');
      }
      return out.join('');
    };
  }
  // A short message can inflate into JSON that takes gigabytes to print or
  // much of the stack to read, inside functions the time limit cannot stop. So
  // nothing is indented, and only shallow JSON with short names is read: a
  // plugin names each field of a payload by its path. build.mjs bounds how far
  // a payload inflates.
  var parse = g.JSON.parse, stringify = g.JSON.stringify;
  g.JSON.stringify = function (value, replacer) { return stringify(value, replacer); };
  g.JSON.parse = function (text, reviver) {
    var s = String(text), depth = 0, quoted = false, length = 0;
    for (var j = 0; j < s.length; j++) {
      var ch = s[j];
      if (quoted) {
        if (ch === '"') quoted = false;
        else { length++; if (ch === '\\') j++; }
      } else if (ch === '"') {
        quoted = true;
        length = 0;
      } else if (ch === '{' || ch === '[') {
        if (++depth > 32) throw new SyntaxError('JSON nested too deeply');
      } else if (ch === '}' || ch === ']') {
        depth--;
      } else if (ch === ':' && length > 128) {
        throw new SyntaxError('JSON name too long');
      }
    }
    return parse(s, reviver);
  };
  // The decoder works in UTC on every computer: the host's time zone must not
  // change what a message says.
  var date = g.Date.prototype;
  var names = ['FullYear', 'Month', 'Date', 'Day', 'Hours', 'Minutes', 'Seconds'];
  for (var i = 0; i < names.length; i++) date['get' + names[i]] = date['getUTC' + names[i]];
  date.getTimezoneOffset = function () { return 0; };
  date.toTimeString = function () { return this.toISOString().slice(11, 19) + ' GMT+0000'; };
})(globalThis);
