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
	if (ctx && ctx.text === undefined) {
		report("request", true);
		takeBack(ctx.sourceElement);
	}
});
document.addEventListener("htmx:after:request", (e) => {
	const ours = e.detail.ctx.response.headers.has("X-Tapeshelf");
	report("request", !ours);
	if (!ours || e.detail.ctx.response.status >= 400) takeBack(e.detail.ctx.sourceElement);
	if (!ours) e.preventDefault();
	// The user has gone on, so the error of the last action is over. The answer may
	// bring a new one. GET is not an action: pages load fragments with it.
	else if (e.detail.ctx.request.method !== "GET") {
		for (const place of document.querySelectorAll(".action-error")) place.replaceChildren();
	}
});

// An answer can be older than what the page shows: a job is pausing when the server
// answers, and paused when the answer arrives, after the event stream has said so. So
// an answer does not replace a fragment that the stream has changed since the request
// began. Nothing is lost, because the stream also has the event of the action itself.
const changed = new Map(); // when the stream has changed a fragment, by its id
document.addEventListener("htmx:before:request", (e) => {
	e.detail.ctx.began = performance.now();
});
document.addEventListener("htmx:before:swap", (e) => {
	const { ctx, tasks } = e.detail;
	const id = (task) => (typeof task.target === "string" ? task.target.slice(1) : task.target?.id);
	if (ctx.sourceElement === document.body) {
		for (const task of tasks) changed.set(id(task), performance.now());
		return;
	}
	for (const task of [...tasks]) {
		if (changed.get(id(task)) >= ctx.began) tasks.splice(tasks.indexOf(task), 1);
	}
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
	const failed = ctx.status !== "swapped" || (ctx.response.status >= 400 && ctx.response.status !== 404);
	report("reload", failed);
	clearTimeout(retry);
	if (failed) retry = setTimeout(() => htmx.trigger(document.body, "stale"), 10000);
});

// A button that says aria-disabled does nothing, but keeps the focus.
//
// The second click of a double click does nothing. hx-sync drops it only while
// the first request runs, and on a home network that is over before the second
// click, which would then hit the button that took the place of the first one. A
// button that submits a plain form would send it twice: the browser then throws the
// first answer away, and with it the PDF of labels that count as printed.
document.addEventListener("click", (e) => {
	const button = e.target.closest("button[hx-action], button[type=submit]");
	if (button && (e.detail > 1 || button.ariaDisabled === "true")) {
		e.preventDefault();
		e.stopPropagation();
	}
}, true);

// A button that copies the text above it. The clipboard exists only for a page over HTTPS
// or from the same computer, and most NAS have neither. The old command still works there.
// If that fails too, the text is selected, and the user presses the keys.
document.addEventListener("click", async (e) => {
	const button = e.target.closest("[data-copy]");
	if (!button) return;
	const text = button.closest(".settings-copy").querySelector("pre");
	const done = async () => {
		if (navigator.clipboard) {
			try {
				await navigator.clipboard.writeText(text.textContent);
				return true;
			} catch { /* not allowed, so try the other way */ }
		}
		getSelection().selectAllChildren(text);
		return document.execCommand("copy");
	};
	button.nextElementSibling.textContent = (await done()) ? button.dataset.copied : button.dataset.selected;
});

// ui.SortableList. Sortable fires the event "end" on the list, which sends the
// new order. Until then, live updates leave the list alone. The fallback mode
// works in the same way with a mouse and a finger.
const entriesBeforeDrag = new WeakMap(); // the entries of a list in their old order
document.addEventListener("htmx:after:process", () => {
	for (const list of document.querySelectorAll("[data-sortable]")) {
		if (!Sortable.get(list)) {
			new Sortable(list, {
				handle: ".sortable-handle",
				forceFallback: true,
				onStart: () => {
					entriesBeforeDrag.set(list, [...list.children].filter((entry) => !entry.matches(".sortable-fallback")));
					list.setAttribute("hx-morph-skip", "");
				},
				onEnd: () => list.removeAttribute("hx-morph-skip"),
			});
			// Sortable also has an event "change" for each step of the way. An InstantForm
			// around the list would take it for a change of one of its fields.
			list.addEventListener("change", (e) => {
				if (e.target === list) e.stopPropagation();
			});
		}
	}
});

// The key Enter in an InstantForm is a change, which is sent, and then a submit, which
// would load a page.
document.addEventListener("submit", (e) => {
	if (e.target.matches("form[data-instant]")) e.preventDefault();
});

// A list that was dragged and an InstantForm show a change before the server has agreed.
// If it does not, they go back to what it sent last.
function takeBack(element) {
	if (element.matches("[data-sortable]")) {
		for (const entry of entriesBeforeDrag.get(element) ?? []) {
			if (entry.parentNode === element) element.append(entry);
		}
	}
	if (element.matches("form[data-instant]")) element.reset();
}
