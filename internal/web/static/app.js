// All of our own JavaScript. Everything else that a page does comes from the
// attributes of htmx; "htmx" in AGENTS.md explains them.

// The notice about the connection. It is there while one of these is in trouble:
// "stream" is silent or broken, "request" got no answer from tapeshelf, and "reload"
// failed, so that the page has missed something.
const trouble = new Set();
const report = (what, wrong) => {
	if (wrong) trouble.add(what); else trouble.delete(what);
	const notice = document.getElementById("shell-connection");
	if (notice) notice.hidden = trouble.size === 0;
};

// A request without any answer means that the server is gone; htmx itself only
// writes that to the console. An answer without our header comes from a proxy: its
// login page with status 200, or an error. It must not replace anything, so htmx
// does not get it.
document.addEventListener("htmx:error", (e) => {
	const ctx = e.detail.ctx;
	if (ctx && ctx.text === undefined) report("request", true);
});
document.addEventListener("htmx:after:request", (e) => {
	const ours = e.detail.ctx.response.headers.has("X-Tapeshelf");
	report("request", !ours);
	if (!ours) e.preventDefault();
});

// The event stream. A proxy can answer it with its login page, too, and htmx then
// takes the end of that page for a lost connection and asks again after half a
// second. A connection can also die without a word. So only a message proves that the
// stream works. tapeshelf sends one at once and then every 25 seconds.
let stream = null; // the connection while we wait for a message
let heard = 0; // when it opened or sent the last message
let proven = false; // it has sent one
document.addEventListener("htmx:sse:after:connection", (e) => {
	stream = e.detail.connection;
	heard = Date.now();
	proven = false;
	stream.config.reconnectDelay = 10000; // the longest one; see htmxConfig
});
document.addEventListener("htmx:sse:before:message", () => {
	heard = Date.now();
	proven = true;
	stream.config.reconnectDelay = 500;
	report("stream", false);
	report("request", false);
});
document.addEventListener("htmx:sse:before:connection", () => {
	if (stream && !proven) report("stream", true);
});
document.addEventListener("htmx:sse:error", () => report("stream", true));
setInterval(() => {
	// Without a reader it is closed, and htmx connects again or the tab is hidden.
	// The clock goes on while a computer sleeps, unlike a timer.
	if (stream?.reader && Date.now() - heard > 60000) {
		report("stream", true);
		stream.reader.cancel(); // htmx takes it for the end and connects again
	}
}, 1000);

// After the event "stale", <main> loads the page again. If it does not get the page,
// the stream would go on as if nothing was missing, so this tries until it works.
let retry;
document.addEventListener("htmx:finally:request", (e) => {
	const ctx = e.detail.ctx;
	if (ctx.sourceElement.id !== "shell-main") return;
	const failed = ctx.status !== "swapped" || ctx.response.status >= 400;
	report("reload", failed);
	clearTimeout(retry);
	if (failed) retry = setTimeout(() => htmx.trigger(document.body, "stale"), 10000);
});

// The second click of a double click does nothing. hx-sync drops it only while
// the first request runs, and on a home network that is over before the second
// click, which would then hit the button that took the place of the first one.
document.addEventListener("click", (e) => {
	if (e.detail > 1 && e.target.closest("button[hx-action]")) {
		e.preventDefault();
		e.stopPropagation();
	}
}, true);

// ui.SortableList. Sortable fires the event "end" on the list, which sends the
// new order. Until then, live updates leave the list alone. The fallback mode
// works in the same way with a mouse and a finger.
document.addEventListener("htmx:after:process", () => {
	for (const list of document.querySelectorAll("[data-sortable]")) {
		if (!Sortable.get(list)) {
			new Sortable(list, {
				handle: ".sortable-handle",
				forceFallback: true,
				onStart: () => list.setAttribute("hx-morph-skip", ""),
				onEnd: () => list.removeAttribute("hx-morph-skip"),
			});
		}
	}
});
