import { describe, expect, it } from 'vitest';
import { readableErrorBody, readErrorBody } from '../src/net/errorBody.js';

const PADDING = '<!-- a padding to disable MSIE and Chrome friendly error page -->\r\n';
const NGINX_502 = `<html>\r\n<head><title>502 Bad Gateway</title></head>\r\n<body>\r\n<center><h1>502 Bad Gateway</h1></center>\r\n<hr><center>nginx/1.24.0 (Ubuntu)</center>\r\n</body>\r\n</html>\r\n${PADDING.repeat(6)}`;

describe('readableErrorBody', () => {
  it('shows a web server page as its title, without the status the caller says', () => {
    expect(readableErrorBody(NGINX_502)).toBe('Bad Gateway');
    expect(readableErrorBody('<!DOCTYPE html>\n<html lang="en"><head><title>\n  Sign  in </title></head></html>')).toBe('Sign in');
    expect(readableErrorBody('<!-- a -->\n<!-- b --><html><head><title>504 Gateway Time-out</title>')).toBe('Gateway Time-out');
  });
  it('says a page came back when the page has no title', () => {
    expect(readableErrorBody('<html><body>oops</body></html>')).toBe('a web page, not an answer from the service');
    expect(readableErrorBody('<html><head><title>502 </title></head></html>')).not.toContain('<');
  });
  it('leaves every other body as sent, trimmed', () => {
    expect(readableErrorBody('{"error":{"message":"no such <html> tag"}}\n')).toBe('{"error":{"message":"no such <html> tag"}}');
    expect(readableErrorBody('  <title> is required\n')).toBe('<title> is required');
    expect(readableErrorBody('<headless> is not a mode')).toBe('<headless> is not a mode');
    expect(readableErrorBody('')).toBe('');
  });
});

describe('readErrorBody', () => {
  it('reads the body of a response', async () => {
    expect(await readErrorBody(new Response(NGINX_502, { status: 502 }))).toBe('Bad Gateway');
  });
});
