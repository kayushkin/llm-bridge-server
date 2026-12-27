// The words of an error answer that a surface can show.
//
// Every service here answers an error in JSON or a line of plain text. The web
// server in front of them answers with a page of its own when the service
// behind it is down, as it is for a second or two during a deploy: a whole HTML
// document, padded with comments. Its only words for a reader are its title.

/** An HTML document, told by how it starts: past any comments, a doctype or an
 *  `<html>`, `<head>` or `<body>` tag. */
const HTML_DOCUMENT = /^(?:<!--[\s\S]*?-->\s*)*<(?:!doctype\s+html|html|head|body)[\s>]/i;

/**
 * `body` as text to show in an error. An HTML page becomes its title without
 * the status number it starts with, since the caller says the status itself:
 * nginx's page for a 502 reads "Bad Gateway". A page with no title says that a
 * web page came back. Anything else is returned as sent, trimmed.
 */
export function readableErrorBody(body: string): string {
  const text = body.trim();
  if (!HTML_DOCUMENT.test(text)) return text;
  const title = /<title[^>]*>([^<]*)<\/title>/i.exec(text)?.[1] ?? '';
  return title.replace(/\s+/g, ' ').trim().replace(/^[45]\d\d\s+/, '') || 'a web page, not an answer from the service';
}

/** Reads the body of an error answer as text to show. */
export async function readErrorBody(response: Pick<Response, 'text'>): Promise<string> {
  return readableErrorBody(await response.text());
}
