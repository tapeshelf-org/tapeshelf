// All of our own JavaScript. Everything else that a page does comes from the
// attributes of htmx; "htmx" in AGENTS.md explains them.

// The notice about the connection. A request without any answer means that the
// server is gone; htmx itself only writes that to the console.
const connection = (lost) => {
	const notice = document.getElementById("shell-connection");
	if (notice) notice.hidden = !lost;
};
document.addEventListener("htmx:sse:error", () => connection(true));
document.addEventListener("htmx:error", (e) => {
	const ctx = e.detail.ctx;
	if (ctx && ctx.text === undefined) connection(true);
});
document.addEventListener("htmx:sse:after:connection", () => connection(false));
document.addEventListener("htmx:after:request", () => connection(false));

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
