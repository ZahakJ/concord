// Message bodies that cost a reader far more than their sender: each was a way
// to freeze or blank the chat of everyone who opened it, until 0.69.36. Shared
// by the e2e spec (messages-hostile-render) and the renderer's unit tests.

// renderInline's own marks typed into the text: a code span of n ampersands,
// a link whose words repeat the code mark k times, and the link mark k times.
// The HTML grows with the product (1,923 characters made 113 million).
export function markBomb(k = 150, amps = 1000) {
  return "`" + "&".repeat(amps) + "`[" + "\x000\x00".repeat(k) + "](https://a.example)" + "\x010\x01".repeat(k);
}

export const HOSTILE = [
  // About 113 million characters of HTML on 0.69.35.
  { name: "mark bomb", body: markBomb(150) },
  // Past V8's longest string: renderMarkdown threw.
  { name: "mark bomb past the string limit", body: markBomb(400) },
  // A quote in a quote, to any depth.
  { name: "quotes to the end, deep", body: ">>>".repeat(3000) + "x" },
  { name: "quotes to the end, one a line", body: ">>> q\n".repeat(2000) },
  // An announcement whose note is a number threw in the row's template.
  {
    name: "announcement with a number for a note",
    body: `[announcement](concord://announce/v1/${Buffer.from(JSON.stringify({ from: 7, author: 8, body: "hi", note: 9 })).toString("base64url")})`,
  },
];
