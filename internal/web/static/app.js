// All of our own JavaScript. Everything else that a page does comes from the
// attributes of htmx; "htmx" in AGENTS.md explains them.

// Nothing on the page moves while somebody presses a mouse button or a finger on it. A press
// takes the focus from a field, which then saves itself, and the answer can come long before the
// button is up. If that puts something else under the mouse, the browser makes no click. So the
// answers of the server, the messages of the stream and the notice about the connection wait
// until the click is over. Then they come in the order in which they have arrived, each in a task
// of its own, as without a press.
//
// Not every press ends with an event: the browser keeps some for itself, such as one on a
// scrollbar or in the list of a <select>. So nothing waits longer than longestPress.
const longestPress = 2000;
let down = 0; // while somebody presses: the timer that ends the wait
const waiting = [];
// still returns a promise if something has to wait for its turn, and nothing otherwise.
const still = () => down || waiting.length ? new Promise((go) => waiting.push(go)) : undefined;
const nextTurn = () => {
	if (down || !waiting.length) return;
	waiting.shift()();
	setTimeout(nextTurn);
};
const pressEnds = () => {
	clearTimeout(down);
	down = 0;
	nextTurn();
};
const pressEndsIn = (ms) => {
	clearTimeout(down);
	down = setTimeout(pressEnds, ms);
};
addEventListener("pointerdown", (e) => {
	if (e.isPrimary && e.button === 0) pressEndsIn(longestPress);
}, true);
// The click of a mouse comes in the same task, and that of a finger a little later.
addEventListener("pointerup", (e) => {
	if (down && e.isPrimary) pressEndsIn(e.pointerType === "mouse" ? 0 : 300);
}, true);
addEventListener("click", () => { if (down) pressEndsIn(0); }, true);
// These presses make no click. A finger that scrolls the page is a "pointercancel".
for (const end of ["pointercancel", "dragstart", "contextmenu", "blur", "visibilitychange"]) addEventListener(end, pressEnds);

// htmx changes the page as soon as it has the text of an answer, or knows that there is none.
document.addEventListener("htmx:config:request", ({ detail: { ctx } }) => {
	const { signal } = ctx.request;
	const turn = async () => {
		await still();
		// Another request has taken the place of this one meanwhile, as hx-sync says.
		if (signal.reason?.name === "AbortError") throw signal.reason;
	};
	ctx.fetch = async (...request) => {
		const response = await fetch(...request).catch(async (error) => {
			await turn();
			throw error;
		});
		const text = response.text.bind(response);
		response.text = () => text().finally(turn);
		return response;
	};
});

// The notice about the connection. It is there while one of these is in trouble:
// "stream" is silent or broken, "request" got no answer from tapeshelf, and "reload"
// failed, so that the page has missed something.
const trouble = new Set();
const report = (what, wrong) => {
	if (wrong) trouble.add(what); else trouble.delete(what);
	const wait = still();
	if (wait) wait.then(showTrouble); else showTrouble();
};
const showTrouble = () => {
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
		failed.set(syncOf(ctx.sourceElement), steps);
		takeBack(ctx.sourceElement);
	}
});
document.addEventListener("htmx:after:request", (e) => {
	const ours = e.detail.ctx.response.headers.has("X-Tapeshelf");
	report("request", !ours);
	const form = e.detail.ctx.sourceElement;
	// What is wrong with a field stands next to it, and what was typed stays there.
	const keep = e.detail.ctx.response.headers.has("X-Tapeshelf-Typed");
	const behind = behindFailure(e.detail.ctx); // before this one counts as a failure itself
	if (!ours || e.detail.ctx.response.status >= 400) {
		failed.set(syncOf(form), steps);
		if (!ours || !keep) takeBack(form);
	}
	if (ours) {
		// A button in a form that saves by itself sends something else than its fields.
		const sent = form.matches("form") ? form : form.closest("form:not([data-instant])");
		for (const place of sent?.querySelectorAll(".field-error") ?? []) place.replaceChildren();
	}
	if (!ours) e.preventDefault();
	// The user has gone on, so the error of the last action is over. The answer may
	// bring a new one. GET is not an action: pages load fragments with it.
	else if (e.detail.ctx.request.method !== "GET") {
		if (!behind) for (const place of document.querySelectorAll(".action-error")) place.replaceChildren();
		// A form that adds an entry is empty again for the next one.
		if (e.detail.ctx.response.status < 400 && form.matches("form[data-reset]")) form.reset();
	}
});

// An answer can be older than what the page shows: a job is pausing when the server
// answers, and paused when the answer arrives, after the event stream has said so. The
// stream can be late, too. Both name the newest event that they know, and neither
// replaces a fragment that knows a newer one. Nothing is lost, because the stream has
// every event.
const shown = new Map(); // the newest event that a fragment knows, by the id of the fragment
let message = 0; // the id of the last message in the stream
document.addEventListener("htmx:sse:before:message", ({ detail }) => {
	const begin = () => {
		message = Number(detail.message.id);
		// After a restart, the server may count from the beginning.
		if (detail.message.event === "stale") shown.clear();
	};
	// During a press, the message waits, and htmx does not read the next one before that.
	const wait = still();
	if (wait) detail.waitUntil(wait.then(begin)); else begin();
});
document.addEventListener("htmx:before:swap", (e) => {
	const { ctx, tasks } = e.detail;
	const state = ctx.sourceElement === document.body ? message : Number(ctx.response.headers.get("X-Tapeshelf-State"));
	if (!state) return; // a whole page, or the message of an error
	for (const task of [...tasks]) {
		const id = typeof task.target === "string" ? task.target.slice(1) : task.target?.id;
		if (shown.get(id) > state) tasks.splice(tasks.indexOf(task), 1);
		else shown.set(id, state);
	}
});

// A request that waits for another one was made before anybody knew how that one ends. If it fails,
// the message stays on the page, also when the next one has worked. And what goes on from a step
// that has failed is not done either: the next "+", or the next entry that somebody has dragged.
let steps = 0; // counts the requests as somebody makes them, whether they have to wait or not
const madeAt = new WeakMap();
const failed = new Map(); // by the queue: the last step before something in it has failed
const syncOf = (element) => element.getAttribute("hx-sync");
const behindFailure = (ctx) => madeAt.get(ctx) <= failed.get(syncOf(ctx.sourceElement));
document.addEventListener("htmx:config:request", (e) => madeAt.set(e.detail.ctx, ++steps));

document.addEventListener("htmx:before:request", (e) => {
	const ctx = e.detail.ctx;
	if (ctx.sourceElement.matches("button[data-repeats], [data-sortable]") && behindFailure(ctx)) {
		e.preventDefault();
		return;
	}
	// The turn of a button that waited for the request before its own, such as that of the
	// arrow of an entry, which has come to the top meanwhile.
	if (ctx.sourceElement.matches('button[aria-disabled="true"]')) {
		e.preventDefault();
		return;
	}
	// A form that saves every change at once. Its requests wait for each other, and htmx
	// has read the fields before that. So the second one would send the version from
	// before the first one, and the server would refuse it. Read them again.
	const form = ctx.request.form;
	// A form that asks for itself. The answer knows every change until now.
	if (ctx.sourceElement.matches("form[hx-get], form[data-refills]")) {
		for (const control of ctx.sourceElement.elements) touched.delete(control);
	}
	if (!ctx.request.body || !syncOf(ctx.sourceElement)?.includes("queue")) return;
	if (ctx.sourceElement.matches("[data-sortable]")) {
		ctx.request.body = bodyOfDrag(ctx);
	} else if (!form) {
		// A button by itself, such as the one that counts one more than the page shows.
		ctx.request.body = new URLSearchParams(JSON.parse(ctx.sourceElement.getAttribute("hx-vals") ?? "{}"));
	} else if (form.isConnected) {
		const fields = new FormData(form);
		takeOrder(fields, form);
		for (const name in ctx.vals ?? {}) fields.set(name, ctx.vals[name]);
		ctx.request.body = new URLSearchParams(fields);
		for (const control of form.elements) touched.delete(control);
	}
});

// The button Back on a page that has changed its own address. htmx would put the page that
// was there into this one, whose event stream is for other fragments. So load it.
document.addEventListener("htmx:before:history:restore", (e) => {
	e.preventDefault();
	if (!summarySide()) location.reload(); // that page brings itself in line, see "popstate" there
});

// The browser ignores the attributes "checked" and "selected" as soon as somebody has
// used a control. Such a tick would stay when another tab removes it, and the next change
// here would put it back. So the control follows the attribute when an update changes it,
// except while the change of the user still waits for its request.
//
// The same goes for what somebody has typed into a field. If the page still has what the
// server has sent before, the user has not changed it since, and it follows. Otherwise it is
// what they are typing, and stays.
const touched = new WeakSet(); // controls whose change no request has sent yet
document.addEventListener("change", (e) => touched.add(e.target), true);
new MutationObserver((changes) => {
	for (const { target, attributeName, oldValue } of changes) {
		if (attributeName === "value") {
			// A hidden field always has the value of its attribute. Setting it would come back here
			// without end, so nothing is set that is the same already.
			const now = target.getAttribute("value") ?? "";
			if (target.matches("input") && target.value === oldValue && now !== oldValue) target.value = now;
		} else if (!touched.has(target.closest("select") ?? target)) target[attributeName] = target.hasAttribute(attributeName);
	}
}).observe(document, { subtree: true, attributes: true, attributeOldValue: true, attributeFilter: ["checked", "selected", "value"] });

// What somebody types while a request is on its way, such as after Save, is not in its answer.
// htmx puts the value of the answer into every field that does not have the focus, so such a
// field gets back what was typed. The form then holds still, as after any other typing.
const typedAt = new WeakMap(); // for each field, how many requests were made when somebody last typed into it
document.addEventListener("input", (e) => typedAt.set(e.target, steps), true);
const textFields = "input:not([type=checkbox], [type=radio], [type=hidden]), textarea";
const typedMeanwhile = new Map(); // by the element that an answer replaces: its fields that were typed into, with their values
const replacedBy = new Map(); // the elements, by the request
document.addEventListener("htmx:before:swap", (e) => {
	const made = madeAt.get(e.detail.ctx);
	if (made === undefined || e.detail.ctx.sourceElement === document.body) return; // a message of the stream
	for (const task of e.detail.tasks) {
		const target = typeof task.target === "string" ? document.querySelector(task.target) : task.target;
		if (!target) continue;
		const fields = [...target.querySelectorAll(textFields)].filter((field) => typedAt.get(field) >= made);
		if (!fields.length) continue;
		typedMeanwhile.set(target, fields.map((field) => [field, field.value]));
		replacedBy.set(e.detail.ctx, [...(replacedBy.get(e.detail.ctx) ?? []), target]);
	}
});
document.addEventListener("htmx:before:settle", (e) => {
	for (const [field, value] of typedMeanwhile.get(e.target) ?? []) {
		if (field.value !== value && field !== document.activeElement) field.value = value;
	}
});
document.addEventListener("htmx:finally:swap", (e) => {
	for (const target of replacedBy.get(e.detail.ctx) ?? []) typedMeanwhile.delete(target);
	replacedBy.delete(e.detail.ctx);
});

// A part of a form that asks what the form would do as it is now, and stores nothing, such as the
// tapes for a chain of snapshots. Its answer has what was typed, which is not what is stored: if it
// went into the attribute, the field would look as if nobody had typed anything, and the next page
// from the server would take the number away. So the attributes stay. And an answer that was made
// before the form was saved does not know what is stored now, so the part asks again.
//
// The button that counts the files is such a part too, but its answer has no fields. If the button is
// gone, the form was saved or loaded again meanwhile, and its numbers are the newer ones.
const answeredAt = new WeakMap(); // for each form, how many requests were made when it got its last answer
document.addEventListener("htmx:before:swap", (e) => {
	const { ctx, tasks } = e.detail;
	const part = ctx.sourceElement;
	if (part.matches("form")) answeredAt.set(part, steps);
	if (!part.matches("[data-asks]")) return;
	if (part.matches("button")) {
		if (!part.isConnected) e.preventDefault();
		return;
	}
	if (madeAt.get(ctx) <= answeredAt.get(part.closest("form"))) {
		e.preventDefault();
		setTimeout(() => part.dispatchEvent(new Event("change")));
		return;
	}
	for (const { fragment } of tasks) {
		for (const field of fragment.querySelectorAll("input[id]")) {
			const here = document.getElementById(field.id);
			if (here) field.setAttribute("value", here.getAttribute("value") ?? "");
		}
	}
});

// The forms of the settings follow what somebody changes in another tab. One in which something
// was typed or is wrong holds still until it is sent: htmx would put the new value over what was
// typed. After a conflict, what was typed comes back as the values of the fields, and data-unsaved
// says that it is not stored. The server then still refuses a change that would take back the one of
// the other tab. What was just saved here, such as "Saved 21:02.", stays too, because the stream
// knows nothing of it.
const typed = (control) => {
	if (control.matches("[aria-invalid]")) return true;
	if (control.matches("select")) return [...control.options].some((option) => option.selected !== option.defaultSelected);
	if (control.matches("[type=checkbox], [type=radio]")) return control.checked !== control.defaultChecked;
	return control.matches("input, textarea") && control.value !== control.defaultValue;
};
let held = [];
document.addEventListener("htmx:before:swap", (e) => {
	const from = e.detail.ctx.sourceElement;
	if (from !== document.body && from.id !== "shell-main") return; // the answer to an action here
	held = [...document.querySelectorAll("[data-own], form[data-holds]")].filter((part) => !part.matches("form") || part.matches("[data-unsaved]") || [...part.elements].some(typed));
	for (const part of held) part.setAttribute("hx-morph-skip", "");
});
document.addEventListener("htmx:finally:swap", () => {
	for (const part of held) part.removeAttribute("hx-morph-skip");
	held = [];
});

// A menu that opens another page with a button. After the button Back, the browser can show the old
// page as somebody has left it, with the choice for the next one. So the menu says again what the
// page shows.
addEventListener("pageshow", (e) => {
	if (!e.persisted) return;
	for (const form of document.querySelectorAll("form[data-pick]")) form.reset();
});

// A list of choices that gets longer while somebody looks at it, such as that of the snapshots.
// When a new choice comes first, the browser takes it for the one that is chosen, if nobody has
// touched the list yet. So what it shows stays.
const shownChoices = new Map(); // by the id of the list
document.addEventListener("htmx:before:swap", () => {
	for (const list of document.querySelectorAll("select[data-keeps]")) shownChoices.set(list.id, list.value);
});
document.addEventListener("htmx:after:swap", () => {
	for (const list of document.querySelectorAll("select[data-keeps]")) {
		const value = shownChoices.get(list.id);
		if (list.value !== value && [...list.options].some((option) => option.value === value)) list.value = value;
	}
	shownChoices.clear();
});

// The lists of places for a copy get the choices that the list named in data-adds has and they do
// not have yet, such as a place that was just added in another tab. What is chosen stays.
document.addEventListener("htmx:after:swap", () => {
	for (const part of document.querySelectorAll("[data-adds]")) {
		for (const { value, label } of document.getElementById(part.dataset.adds)?.children ?? []) {
			for (const list of part.querySelectorAll("select")) {
				if (![...list.options].some((option) => option.value === value)) list.add(new Option(label, value));
			}
		}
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
// the stream would go on as if nothing was missing, so this tries until it works. A part that
// the stream has brought meanwhile can be newer than the same part in the answer. Such an
// answer is not used, and the page is loaded once more. If that happens again and again, as
// on a slow network during a job, the answer is better than what the page has.
let retry;
let overtaken = false;
let unused = 0; // answers, one after the other
document.addEventListener("htmx:before:request", (e) => {
	if (e.detail.ctx.sourceElement.id === "shell-main") overtaken = false;
});
document.addEventListener("htmx:sse:before:message", (e) => {
	if (!e.detail.message.event) overtaken = true;
});
document.addEventListener("htmx:before:swap", (e) => {
	if (e.detail.ctx.sourceElement.id !== "shell-main") return;
	if (overtaken && unused < 3) {
		unused++;
		e.preventDefault();
	} else unused = 0;
});
document.addEventListener("htmx:finally:request", (e) => {
	const ctx = e.detail.ctx;
	if (ctx.sourceElement.id !== "shell-main") return;
	const failed = ctx.status !== "swapped" || (ctx.response.status >= 400 && ctx.response.status !== 404);
	report("reload", failed);
	clearTimeout(retry);
	if (failed || overtaken) retry = setTimeout(() => htmx.trigger(document.body, "stale"), failed ? 10000 : 1000);
});

// The grid of the page Photos knows nothing of htmx. This element is empty, and comes
// when a photo may have got a tape or a preview. A page without any photo has no grid, and
// is loaded again, because the first photos may be there.
document.addEventListener("htmx:after:settle", (e) => {
	if (e.target.id !== "photos-changed") return;
	const grid = document.getElementById("photos-grid");
	if (grid) grid.dispatchEvent(new Event("photogrid:refresh"));
	else htmx.trigger(document.body, "stale");
});

// A button that says aria-disabled does nothing, but keeps the focus. If an answer has come during
// the press, the button may work as soon as the page shows that answer, such as after a change of
// the field before it. Then the click counts.
//
// The second click of a double click does nothing. hx-sync drops it only while
// the first request runs, and on a home network that is over before the second
// click, which would then hit the button that took the place of the first one. A
// button that submits a plain form would send it twice: the browser then throws the
// first answer away, and with it the PDF of labels that count as printed.
//
// A button with data-repeats does one more step with each click, also with a fast one. It must
// be the button of the first click: the arrow of another entry can have come under the mouse.
let clicked = null; // the button of the first one of several fast clicks
document.addEventListener("click", (e) => {
	const button = e.target.closest("button[hx-action], button[type=submit]");
	if (e.detail <= 1) clicked = button;
	const again = e.detail > 1 && !(button === clicked && button?.matches("[data-repeats]"));
	if (button && (again || button.ariaDisabled === "true")) {
		e.preventDefault();
		e.stopPropagation();
		const { id } = button;
		if (!again && waiting.length) still().then(() => {
			if (button.isConnected && button.id === id && button.ariaDisabled !== "true") button.click();
		});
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

// A secret is on the page only until somebody leaves it. A browser keeps the page as it was
// for the button Back, so the secret goes first. Who comes back gets the page anew.
let hadSecret = false;
window.addEventListener("pagehide", () => {
	for (const secret of document.querySelectorAll("[data-secret]")) {
		secret.remove();
		hadSecret = true;
	}
});
window.addEventListener("pageshow", (e) => {
	if (e.persisted && hadSecret) location.reload();
});

// The form of Choose items, which sends every tick. A folder of which only a part goes on
// tape has a box in between, which HTML cannot say. And a box that the user has not touched
// since the last request shows what the server says, also if the server has not taken a tick.
const boxes = (within) => [...within.querySelectorAll("input[type=checkbox]:enabled")];
function showBoxes() {
	for (const form of document.querySelectorAll("form[data-choose]")) {
		for (const box of form.querySelectorAll("input[type=checkbox]")) {
			if (touched.has(box)) continue;
			box.checked = box.defaultChecked;
			box.indeterminate = "mixed" in box.dataset;
		}
	}
}
document.addEventListener("htmx:after:process", showBoxes);
// The button that was pressed can be gone then, such as the one of a folder in the list. The
// keyboard goes on at the heading of the list.
let pressed = null;
document.addEventListener("htmx:before:swap", () => { pressed = document.activeElement?.closest("form[data-choose]"); });
document.addEventListener("htmx:after:swap", (e) => {
	showBoxes();
	// On a phone, the button of a dialog can be far below the field that is wrong.
	if (e.detail.ctx?.response?.headers.has("X-Tapeshelf-Typed")) document.querySelector(".field-error:not(:empty)")?.scrollIntoView({ block: "nearest" });
	// In the dialog, the field can be anywhere on the right side.
	if (e.detail.ctx?.response?.status >= 400) document.querySelector('dialog [aria-invalid="true"]')?.scrollIntoView({ block: "center" });
	if (pressed && document.activeElement === document.body) document.querySelector("form[data-choose] [tabindex='-1']")?.focus();
});
// A click with the key Shift does to all boxes since the last one what it does to this one.
let lastBox = ""; // its id, because an element can be another box after an answer
document.addEventListener("click", (e) => {
	if (!e.target.matches("form[data-choose] tbody input[type=checkbox]")) return;
	const all = boxes(e.target.closest("tbody"));
	const from = all.findIndex((box) => box.id === lastBox), to = all.indexOf(e.target);
	if (e.shiftKey && from >= 0) {
		for (const box of all.slice(Math.min(from, to), Math.max(from, to) + 1)) {
			box.checked = e.target.checked;
			box.indeterminate = false;
			touched.add(box);
		}
	}
	lastBox = e.target.id;
});

// ui.SortableList. Sortable fires the event "end" on the list, which sends the new order. Until
// then, live updates leave the list alone. The fallback mode works in the same way with a mouse
// and a finger.
//
// Somebody can drag the next entry while the request of the last one still runs. So a drag is
// remembered as what it is, "this entry after that one". When its turn comes, it is made in the
// order that the server has sent by then, with the version of that order. Until its answer is
// there, the page shows it on top of whatever the server sends, so no answer puts an older order
// back.
//
// For each list: the order and the version that the server has sent last, the drags without an
// answer, and the one that goes on now.
const lists = new WeakMap();
const itemsOf = (list) => [...list.querySelectorAll("[name=item]")].map((field) => field.value);
const entryOf = (list, item) => [...list.children].find((entry) => entry.querySelector("[name=item]").value === item);
const sentWith = (list) => ({ order: itemsOf(list), version: list.querySelector("[name=version]")?.value });
document.addEventListener("htmx:after:process", () => {
	for (const list of document.querySelectorAll("[data-sortable]")) {
		if (!Sortable.get(list)) {
			const state = { ...sentWith(list), drags: [], now: null };
			lists.set(list, state);
			new Sortable(list, {
				handle: ".sortable-handle",
				forceFallback: true,
				onStart: () => {
					// late means that somebody else has changed the order since then.
					state.now = { version: state.version, late: false };
					list.setAttribute("hx-morph-skip", "");
					pressEnds(); // the rest of the page goes on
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
// The end of a drag, before htmx hears of it.
document.addEventListener("end", (e) => {
	const { target: list, item: entry } = e;
	const state = lists.get(list);
	if (!state?.now) return;
	const after = e.newIndex > e.oldIndex || !entry.nextElementSibling;
	const by = after ? entry.previousElementSibling : entry.nextElementSibling;
	const item = (entry) => entry?.querySelector("[name=item]").value;
	state.drags.push({ item: item(entry), by: item(by), after, seen: itemsOf(list), ...state.now });
	state.now = null;
}, true);
document.addEventListener("htmx:config:request", ({ detail: { ctx } }) => {
	const drag = lists.get(ctx.sourceElement)?.drags.at(-1);
	if (drag) drag.ctx = ctx;
});
// bodyOfDrag returns what a drag sends when its turn comes. If it was late, or if one of its two
// entries is gone, that is what somebody has seen, with its old version. Then the server says
// that the order has changed.
function bodyOfDrag(ctx) {
	const { order, version, drags } = lists.get(ctx.sourceElement);
	const drag = drags.find((drag) => drag.ctx === ctx);
	const fits = !drag.late && order.includes(drag.item) && order.includes(drag.by);
	let items = drag.seen;
	if (fits) {
		items = order.filter((item) => item !== drag.item);
		items.splice(items.indexOf(drag.by) + (drag.after ? 1 : 0), 0, drag.item);
	}
	const body = new URLSearchParams(items.map((item) => ["item", item]));
	if (version !== undefined) body.append("version", fits ? version : drag.version);
	return body;
}
// takeOrder puts the order of the server into the fields of a form with a list. The page can show
// a drag that comes later, and a list in which somebody is dragging has missed the last updates.
function takeOrder(fields, form) {
	const list = form.querySelector("[data-sortable]"), state = lists.get(list);
	if (!state) return;
	const others = [...form.querySelectorAll("[name=item]")].filter((field) => !list.contains(field)).map((field) => field.value);
	fields.delete("item");
	for (const item of [...state.order, ...others]) fields.append("item", item);
	if (state.version !== undefined) fields.set("version", state.version);
}
const acting = new Set(); // the actions that run
document.addEventListener("htmx:before:request", ({ detail: { ctx } }) => {
	if (ctx.request.method !== "GET") acting.add(ctx);
});
document.addEventListener("htmx:finally:request", (e) => acting.delete(e.detail.ctx));
document.addEventListener("htmx:after:request", ({ detail: { ctx } }) => {
	const state = lists.get(ctx.sourceElement);
	if (state) state.drags = state.drags.filter((drag) => drag.ctx !== ctx); // the answer has it, or why not
});
document.addEventListener("htmx:before:swap", (e) => {
	if (e.defaultPrevented) return;
	for (const list of document.querySelectorAll("[data-sortable]")) {
		const state = lists.get(list);
		for (const { fragment } of e.detail.tasks) {
			const same = [...fragment?.querySelectorAll("[data-sortable]") ?? []].find((other) => other.getAttribute("hx-action") === list.getAttribute("hx-action"));
			if (!state || !same) continue;
			const sent = sentWith(same);
			// A change that comes while nothing of this page is on its way is that of somebody else.
			if (state.now && sent.version !== state.version && acting.size === 0) state.now.late = true;
			Object.assign(state, sent);
		}
	}
});
document.addEventListener("htmx:after:swap", () => {
	for (const list of document.querySelectorAll("[data-sortable]")) {
		const state = lists.get(list);
		if (!state || state.now) continue;
		for (const { item, by, after } of state.drags) {
			const entry = entryOf(list, item), other = entryOf(list, by);
			if (!entry || !other || entry === (after ? other.nextElementSibling : other.previousElementSibling)) continue;
			if (after) other.after(entry); else other.before(entry);
		}
	}
});

// The key Enter in a field with a button of its own presses that button, and not the one that
// sends the whole form. The button gets the focus, because the field is another one afterwards.
// Until the key is up, it must not press the button again.
let enterIsDown = false;
document.addEventListener("keyup", (e) => { if (e.key === "Enter") enterIsDown = false; });
document.addEventListener("keypress", (e) => { if (enterIsDown && e.key === "Enter") e.preventDefault(); });
document.addEventListener("keydown", (e) => {
	if (e.key !== "Enter" || e.isComposing) return;
	enterIsDown &&= e.repeat; // the key can come up in another window
	if (enterIsDown) e.preventDefault();
	// A link opens its dialog as soon as the key is down. If the dialog is there before the key
	// is up, its button × has the focus, and must not be pressed.
	if (e.target.matches('a[aria-haspopup="dialog"]')) enterIsDown = true;
	if (enterIsDown || !e.target.matches("[data-enter]")) return;
	enterIsDown = true;
	e.preventDefault();
	const button = document.getElementById(e.target.dataset.enter);
	button?.focus();
	button?.click();
});

// The key Enter in an InstantForm is a change, which is sent, and then a submit, which
// would load a page.
document.addEventListener("submit", (e) => {
	if (e.target.matches("form[data-instant], form[data-choose]")) e.preventDefault();
});

// A list that was dragged and an InstantForm show a change before the server has agreed.
// If it does not, they go back to what it sent last.
function takeBack(element) {
	const state = lists.get(element);
	if (state) {
		state.drags = [];
		// Nothing moves under the mouse. What is dragged now was begun in the order that has failed.
		if (state.now) state.now.late = true;
		else element.append(...state.order.map((item) => entryOf(element, item)).filter(Boolean));
	}
	if (element.matches("form[data-instant]")) element.reset();
}

// ui.Dialog. A dialog opens as soon as it is in the page, whether a button has loaded it or
// the page came with it. It exists only while it is open.
document.addEventListener("htmx:after:process", () => {
	for (const dialog of document.querySelectorAll("dialog[data-modal]:not([open], [data-closed])")) {
		dialog.showModal();
		dialog.querySelector('[role="treeitem"][tabindex="0"]')?.focus(); // and not the button ×
	}
});
const shut = (dialog) => {
	dialog.dataset.closed = "";
	dialog.close();
};
document.addEventListener("click", (e) => {
	const button = e.target.closest("[data-close]");
	if (button) shut(button.closest("dialog"));
});
document.addEventListener("cancel", ({ target }) => { // the key Esc
	if (target.matches("dialog[data-modal]")) target.dataset.closed = "";
}, true);
document.addEventListener("close", ({ target: dialog }) => {
	if (!dialog.matches("dialog[data-modal]")) return;
	const { opener, page } = dialog.dataset;
	if (page) history.replaceState(history.state, "", page);
	dialog.remove();
	// The browser gives the focus back to the button. It cannot if the page came with the
	// dialog, and Safari does not focus a link that is clicked.
	if (document.activeElement === document.body) document.getElementById(opener)?.focus();
}, true);
document.addEventListener("htmx:finally:request", (e) => {
	const { sourceElement, status, request, response } = e.detail.ctx;
	// What a dialog asks for itself is no action: the form that knows about each choice, and
	// what somebody wants to see in between, in data-stays.
	if (sourceElement.matches("form[data-refills], [data-stays] *")) return;
	const dialog = sourceElement.closest("dialog[data-modal]");
	if (dialog && request.method !== "GET" && status === "swapped" && response.status < 400) shut(dialog);
});

// A form that loads another part of the page after each change, such as what is known about
// a chosen folder. Until the answer is there, the buttons in that part still belong to the
// choice before, so they do nothing. The answer has them anew.
const refills = new WeakMap(); // how many requests of a form run, and the buttons that it has switched off
document.addEventListener("htmx:before:request", (e) => {
	const form = e.detail.ctx.sourceElement;
	if (!form.matches("form[data-refills]")) return;
	const now = refills.get(form) ?? { running: 0, off: [] };
	refills.set(form, now);
	now.running++;
	for (const button of document.querySelectorAll(form.getAttribute("hx-target") + ' button[hx-action]:not([aria-disabled="true"])')) {
		button.ariaDisabled = "true";
		now.off.push(button);
	}
});
document.addEventListener("htmx:finally:request", (e) => {
	const { sourceElement: form, status } = e.detail.ctx;
	const now = refills.get(form);
	if (!now || --now.running > 0) return;
	refills.delete(form);
	if (status !== "swapped") for (const button of now.off) button.ariaDisabled = null;
});
document.addEventListener("submit", (e) => {
	if (e.target.matches("form[data-refills]")) e.preventDefault(); // Enter is a change
});
// Nothing in that part depends on a field with data-quiet. Otherwise, a button that somebody
// clicks directly after typing would still be switched off.
document.addEventListener("change", (e) => {
	if (e.target.matches("[data-quiet]")) e.stopPropagation();
}, true);

// ui.Tree. One entry has tabindex 0, so Tab goes to the tree and past it, and the keys
// move within it. The box in an entry is only a picture: the entry itself has the focus. What
// is chosen are the hidden fields in the element with data-chosen, in the same form.
const entriesOf = (tree) => [...tree.querySelectorAll('[role="treeitem"]')].filter((entry) => entry.checkVisibility());
const treeOf = (entry) => entry.closest('[role="tree"]');
const moveTo = (entry) => {
	for (const before of treeOf(entry).querySelectorAll('[tabindex="0"]')) before.tabIndex = -1;
	entry.tabIndex = 0;
	entry.focus();
};
// The event does not bubble, or the entries around this one would load too.
const load = (element) => element.dispatchEvent(new CustomEvent("open"));
// The field above a tree sends which entries are open, so that the tree in its answer has the
// same ones. An entry that the field hides stays open in this list.
const noteOpen = (entry, open) => {
	const place = entry.closest("dialog")?.querySelector("[data-open]");
	if (!place) return;
	for (const field of [...place.children]) if (field.value === entry.dataset.value) field.remove();
	if (open) place.append(hiddenField(place.dataset.open, entry.dataset.value));
};
const hiddenField = (name, value) => Object.assign(document.createElement("input"), { type: "hidden", name, value });
const unfold = (entry, open) => {
	entry.ariaExpanded = String(open);
	noteOpen(entry, open);
	const inside = entry.querySelector(':scope > [role="group"]');
	if (open && (!inside.firstElementChild || inside.querySelector(":scope > [data-again]"))) load(inside);
};
const placeOf = (tree) => tree.closest("form")?.querySelector("[data-chosen]");
const fieldsIn = (place) => [...place.children].filter((field) => field.name === place.dataset.chosen);
// drawTree shows in the boxes what is chosen. An entry comes with a chosen one around it, unless
// it is apart. A line between says that something in the entry is chosen, also if it is closed.
function drawTree(tree) {
	const place = placeOf(tree);
	if (!place) return;
	const chosen = new Set(fieldsIn(place).map((field) => field.value));
	const around = new Set();
	for (let value of chosen) while ((value = value.slice(0, value.lastIndexOf("/"))) && !around.has(value)) around.add(value);
	const draw = (list, within) => {
		for (const entry of list.children) {
			if ("all" in entry.dataset) entry.hidden = within;
			const { value } = entry.dataset;
			if (value === undefined) continue;
			const included = within && !("apart" in entry.dataset) && !chosen.has(value);
			const box = entry.querySelector(":scope > .tree-row > input");
			box.checked = included || chosen.has(value);
			box.indeterminate = !box.checked && around.has(value);
			box.disabled = included || (!box.checked && "why" in entry.dataset);
			entry.ariaChecked = box.indeterminate ? "mixed" : String(box.checked);
			entry.ariaDisabled = box.disabled ? "true" : null;
			const inside = entry.querySelector(':scope > [role="group"]');
			if (inside) draw(inside, included || (chosen.has(value) && !("alone" in place.dataset)));
		}
	};
	draw(tree, false);
}
const drawTrees = () => document.querySelectorAll('form [role="tree"]').forEach(drawTree);
document.addEventListener("htmx:after:process", drawTrees);
document.addEventListener("htmx:after:swap", drawTrees);
const say = (tree, text) => { tree.parentElement.querySelector(".tree-said").textContent = text; };
const changed = (place) => {
	drawTrees();
	place.dispatchEvent(new Event("change", { bubbles: true }));
};
// choose adds or removes entries. One that cannot change says why.
const choose = (tree, entries, on) => {
	const place = placeOf(tree);
	if (!place) return;
	const before = new Map(fieldsIn(place).map((field) => [field.value, field]));
	say(tree, "");
	let some = false;
	for (const entry of entries) {
		const { value, why } = entry.dataset;
		if (entry.ariaDisabled === "true") {
			if (entries.length === 1) say(tree, why ?? tree.dataset.included);
		} else if (on !== before.has(value)) {
			some = true;
			if (on) place.append(hiddenField(place.dataset.chosen, value));
			else before.get(value).remove();
		}
	}
	if (some) changed(place);
};
// The entry that was pressed last, where a range with Shift begins. It is known by its id,
// because an element can be another entry after an answer.
let lastEntry = "";
const press = (entry, range) => {
	const tree = treeOf(entry);
	if (entry.matches("[data-more]")) load(entry);
	else if ("all" in entry.dataset) {
		const place = placeOf(tree);
		if (!place) return;
		say(tree, "");
		place.append(hiddenField("all", entry.dataset.all), hiddenField("names", entry.dataset.names));
		changed(place);
		moveTo(entry.nextElementSibling); // this line goes away if its answer has everything
	} else if (entry.dataset.value !== undefined) {
		const all = [...entry.parentElement.children].filter((other) => other.dataset.value !== undefined);
		const from = all.findIndex((other) => other.id === lastEntry), to = all.indexOf(entry);
		const on = entry.ariaChecked !== "true";
		if (range && from >= 0) choose(tree, all.slice(Math.min(from, to), Math.max(from, to) + 1), on);
		else choose(tree, [entry], on);
		lastEntry = entry.id;
	}
};
// A button that takes one entry out of the choice, or all. Its line goes with it, so the focus
// goes to the next one, or to the tree.
document.addEventListener("click", (e) => {
	const button = e.target.closest("[data-drop]");
	if (!button) return;
	const form = button.closest("form"), place = form.querySelector("[data-chosen]");
	const { drop } = button.dataset;
	const line = drop && button.closest("li");
	const next = (line?.nextElementSibling ?? line?.previousElementSibling)?.querySelector("[data-drop]");
	for (const field of [...place.children]) if (!drop || field.value === drop) field.remove();
	(next || form.querySelector('[role="treeitem"][tabindex="0"]'))?.focus();
	changed(place);
});
// The field above a tree. A path in it can open folders by itself. The key Enter goes on in the
// tree, at the folder that the field has found.
let goOn = false;
document.addEventListener("submit", (e) => {
	if (e.target.querySelector("[data-open]")) goOn = true;
}, true);
document.addEventListener("htmx:finally:request", ({ detail: { ctx } }) => {
	const form = ctx.sourceElement;
	if (!form.matches("form") || !form.querySelector("[data-open]") || ctx.status !== "swapped") return;
	const tree = form.closest("dialog")?.querySelector('[role="tree"]');
	if (!tree) return;
	for (const entry of tree.querySelectorAll('[aria-expanded="true"]')) noteOpen(entry, true);
	const at = tree.querySelector('[tabindex="0"]');
	if (goOn) at?.focus();
	at?.scrollIntoView({ block: "nearest" });
	goOn = false;
});
// The entries that a TreeMore loads take its place, and the first of them gets its focus.
const beforeMore = new WeakMap(); // by request, because htmx forgets which element it was
document.addEventListener("htmx:before:request", ({ detail: { ctx } }) => {
	if (ctx.sourceElement.matches("[data-more]")) beforeMore.set(ctx, ctx.sourceElement.previousElementSibling);
});
document.addEventListener("htmx:finally:request", (e) => {
	const before = beforeMore.get(e.detail.ctx);
	if (before && document.activeElement.matches("body, dialog")) moveTo(before.nextElementSibling ?? before);
});
document.addEventListener("click", (e) => {
	const row = e.target.closest(".tree-row");
	if (!row) return;
	const entry = row.parentElement;
	moveTo(entry);
	if (e.target.matches(".tree-toggle") && entry.ariaExpanded) unfold(entry, entry.ariaExpanded === "false");
	else press(entry, e.shiftKey);
});
// A click with Shift would select the text between.
document.addEventListener("mousedown", (e) => {
	if (e.shiftKey && e.target.closest(".tree-row")) e.preventDefault();
});
document.addEventListener("keydown", (e) => {
	const entry = e.target;
	if (!entry.matches?.('[role="treeitem"]') || e.ctrlKey || e.metaKey || e.altKey) return;
	const all = entriesOf(entry.closest('[role="tree"]'));
	const at = all.indexOf(entry);
	let next;
	switch (e.key) {
	case "ArrowDown": next = all[at + 1]; break;
	case "ArrowUp": next = all[at - 1]; break;
	case "Home": next = all[0]; break;
	case "End": next = all.at(-1); break;
	case "ArrowRight":
		if (entry.ariaExpanded === "false") unfold(entry, true);
		else next = entry.querySelector('[role="treeitem"]');
		break;
	case "ArrowLeft":
		if (entry.ariaExpanded === "true") unfold(entry, false);
		else next = entry.parentElement.closest('[role="treeitem"]');
		break;
	case "Enter":
	case " ": if (!e.repeat) press(entry, e.shiftKey); break; // the key can still be down from the button
	default:
		if (e.key.length !== 1) return;
		next = [...all.slice(at + 1), ...all.slice(0, at)].find((other) => other.querySelector(".tree-label")?.textContent.toLowerCase().startsWith(e.key.toLowerCase()));
	}
	e.preventDefault();
	if (!next) return;
	moveTo(next);
	if (e.shiftKey && e.key.startsWith("Arrow") && entry.ariaChecked === "true") choose(treeOf(next), [next], true);
});

// The frame on the page Summary. What is in it can be a page of somebody else, and all that it
// may say is which entry was chosen. The server looks whether there is such an entry. A view
// that never stops talking costs a few requests a second, and the last one counts.
const pathOfMessage = (e) => {
	const frame = document.querySelector("iframe[data-summary-frame]");
	if (!frame || e.source !== frame.contentWindow || e.data?.type !== "tapeshelf-summary-open") return null;
	const { path } = e.data;
	return typeof path === "string" && path.length <= 4096 && new TextEncoder().encode(path).length <= 4096 ? path : null;
};

// What stands beside the frame: what is selected, and the panel of the entry that is open. The
// server makes both, and here is only where they stand, and what the address and the history say.
// The frame never loads again for it.
const summarySide = () => document.querySelector("[data-summary-side]");
const panelCovers = matchMedia("(width < 1100px)"); // as in app.css
let openEntry = ""; // the path of the entry that is open
// What somebody has done that no answer has counted yet: the entry that he has chosen, and what
// he has changed in the selection, first "Select nothing", then "Select all" for an entry, then the ticks
// by their values. Each question has all of it, so it can take the place of the one before it.
let chosen = null, cleared = null, allOf = null;
const ticks = new Map();
let entryIsOld = false; // something has happened, so ask for the same again
let question = null; // the last one, until it has an answer
let news = false; // since then
let asking; // the timer until the next question
const isQuestion = (e) => e.detail.ctx.sourceElement.matches("form[data-summary-chosen]");
// The hidden fields in the box are the selection, as Find and restore has it in its address.
const selectedFields = () => [...document.querySelectorAll("[data-summary-selection] input")].map(({ name, value }) => [name, value]);
const askForEntry = () => {
	asking = undefined;
	const form = document.querySelector("form[data-summary-chosen]");
	if (!form || !news) return;
	news = entryIsOld = false;
	question = { chosen, cleared, allOf, ticks: new Map(ticks) };
	form.elements.path.value = chosen?.path ?? "";
	form.elements.open.value = openEntry;
	const fields = selectedFields();
	if (cleared) fields.push(["clear", "1"]);
	if (allOf) fields.push(["all", allOf.path]);
	for (const [value, on] of ticks) fields.push([on ? "add" : "drop", value]);
	form.querySelector("[data-summary-more]").replaceChildren(...fields.map(([name, value]) => Object.assign(document.createElement("input"), { type: "hidden", name, value })));
	htmx.trigger(form, "chosen");
	asking = setTimeout(askForEntry, 250);
};
const ask = () => {
	news = true;
	if (!asking) askForEntry();
};
window.addEventListener("message", (e) => {
	const path = pathOfMessage(e);
	if (path === null) return;
	// A view may say at any time what is chosen. It may cover the page, and add something for the
	// button Back, only if somebody has just clicked or pressed a key.
	const byUser = navigator.userActivation?.isActive ?? true;
	if (panelCovers.matches && !byUser) return;
	chosen = { path, byUser };
	ask();
});
document.addEventListener("click", (e) => {
	if (e.target.closest("[data-summary-close]")) closeEntry();
	if (e.target.closest("[data-summary-clear]")) {
		cleared = {};
		allOf = null;
		ticks.clear();
		drawTicks();
		ask();
	}
	const all = e.target.closest("[data-summary-all]");
	if (all) {
		allOf = { path: all.dataset.summaryAll };
		for (const tick of ticksOfPanel()) ticks.delete(tick.value);
		drawTicks();
		ask();
	}
	const version = e.target.closest("a[data-summary-path]");
	if (!version || e.button || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
	e.preventDefault();
	chosen = { path: version.dataset.summaryPath, byUser: true };
	ask();
});
document.addEventListener("change", (e) => {
	if (!e.target.matches("[data-summary-tick]")) return;
	ticks.set(e.target.value, e.target.checked);
	ask();
});
// With another tape, the page loads again, and what is selected stays.
document.addEventListener("formdata", (e) => {
	if (summarySide() && e.target.matches("form[data-pick]")) for (const [name, value] of selectedFields()) e.formData.append(name, value);
});
const ticksOfPanel = () => document.querySelectorAll("[data-summary-tick]");
// drawTicks shows what the server knows, and what it is going to know.
function drawTicks() {
	for (const tick of ticksOfPanel()) tick.checked = ticks.get(tick.value) ?? (allOf?.path === openEntry || !cleared && tick.defaultChecked);
}
document.addEventListener("htmx:before:request", (e) => {
	if (question && isQuestion(e)) question.ctx = e.detail.ctx;
});
let hadFocus = false;
document.addEventListener("htmx:before:swap", (e) => {
	if (!isQuestion(e)) return;
	if (question?.ctx !== e.detail.ctx) e.detail.tasks.length = 0; // somebody has closed the panel
	hadFocus = summarySide().contains(document.activeElement);
});
document.addEventListener("htmx:finally:request", (e) => {
	const { ctx } = e.detail;
	if (!isQuestion(e) || question?.ctx !== ctx) return; // another one has taken its place
	const { chosen: path, cleared: clear, allOf: all, ticks: sent } = question;
	question = null;
	if (chosen === path) chosen = null;
	if (cleared === clear) cleared = null;
	if (allOf === all) allOf = null;
	for (const [value, on] of sent) if (ticks.get(value) === on) ticks.delete(value);
	// After an error, everything is as it was before, and the server has said why.
	if (ctx.status === "swapped" && ctx.response.status < 400) {
		summarySide().querySelector(".action-error").replaceChildren();
		showEntry(path?.byUser);
	}
	drawTicks();
	if (entryIsOld) ask();
});
document.addEventListener("htmx:after:settle", (e) => {
	if (e.target.id !== "summary-changed") return;
	entryIsOld = true;
	if (!question && (openEntry || selectedFields().length)) ask();
});

const pathOfAddress = () => new URLSearchParams(location.search).get("entry") ?? "";
// keepAddress puts the open entry and the selection into the address. With adds, that is a step
// for the button Back.
const keepAddress = (path, state = history.state, adds = false) => {
	const address = new URL(location);
	for (const name of ["entry", "file", "item", "folder", "photos", "picked"]) address.searchParams.delete(name);
	if (path) address.searchParams.set("entry", path);
	for (const [name, value] of selectedFields()) address.searchParams.append(name, value);
	if (adds || address.href !== location.href) history[adds ? "pushState" : "replaceState"](state, "", address);
};
// showEntry brings the place, the address and the history in line with what the server has sent.
function showEntry(byUser) {
	const place = summarySide(), { entry = "", says = "", selected } = place.querySelector(".summary-side-in").dataset;
	if (entry !== openEntry) document.querySelector("[data-summary-status]").textContent = says;
	// Only the first entry is a step for the button Back, which closes the panel.
	const opens = Boolean(entry && !openEntry && byUser && entry !== pathOfAddress());
	openEntry = entry;
	keepAddress(entry, { ...history.state, summaryEntry: Boolean(opens || entry && history.state?.summaryEntry) }, opens);
	arrangeSide();
	if (selected !== saidSelected) place.querySelector("[data-summary-selected]").textContent = saidSelected = selected;
	// The button "Select nothing" goes with the box.
	if (hadFocus && !place.contains(document.activeElement)) {
		const title = document.getElementById("summary-title");
		if (title) title.focus(); else focusFrame();
	}
}
function focusFrame() {
	const frame = document.querySelector("iframe[data-summary-frame]");
	if (document.activeElement !== frame) frame?.focus();
}
let saidSelected;
// arrangeSide shows the place if there is something in it: beside the frame, or the panel over the
// whole page as a dialog, which then has the focus.
function arrangeSide() {
	const place = summarySide();
	const name = openEntry ? "summary-title" : document.getElementById("summary-selected")?.id;
	if (name) place.setAttribute("aria-labelledby", name); else place.removeAttribute("aria-labelledby");
	if (openEntry && panelCovers.matches) {
		if (place.matches(":modal")) return;
		place.removeAttribute("open");
		place.showModal();
		document.getElementById("summary-title").focus();
	} else {
		if (place.matches(":modal")) place.close();
		place.toggleAttribute("open", Boolean(name));
	}
}
// forgetEntry takes the panel away, and gives the focus back to the frame. What is selected stays.
function forgetEntry() {
	const unanswered = question;
	chosen = question = null;
	openEntry = "";
	const content = summarySide().querySelector(".summary-side-in");
	delete content.dataset.entry;
	for (const part of content.querySelectorAll("[data-summary-panel]")) part.remove();
	arrangeSide();
	focusFrame();
	keepAddress("");
	if (unanswered || cleared || allOf || ticks.size) ask();
}
function closeEntry() {
	if (!openEntry) return;
	if (history.state?.summaryEntry) history.back(); // and popstate does the rest
	else forgetEntry();
}
addEventListener("popstate", () => {
	if (!summarySide()) return;
	// Chrome takes the focus out of the frame now and gives it back a moment later, but not always.
	if (document.activeElement?.matches("iframe")) setTimeout(() => {
		if (document.activeElement === document.body) focusFrame();
	}, 100);
	const path = pathOfAddress();
	if (path === openEntry) keepAddress(path); // what is selected belongs to no step of the history
	else if (!path) forgetEntry();
	else {
		chosen = { path, byUser: false };
		ask();
	}
});
document.addEventListener("keydown", (e) => {
	if (e.key !== "Escape" || !e.target.closest("[data-summary-side]") || summarySide().matches(":modal")) return;
	closeEntry();
});
document.addEventListener("cancel", (e) => { // Esc, or the button Back of a phone, in the dialog
	if (e.target !== summarySide()) return;
	e.preventDefault();
	closeEntry();
}, true);
document.addEventListener("close", (e) => { // a browser does not wait for a second "cancel"
	if (e.target === summarySide() && openEntry && panelCovers.matches && !e.target.open) closeEntry();
}, true);
if (summarySide()) {
	panelCovers.addEventListener("change", arrangeSide);
	({ entry: openEntry = "", selected: saidSelected } = summarySide().querySelector(".summary-side-in").dataset);
	keepAddress(openEntry);
	drawTicks(); // a browser keeps them over a reload
	arrangeSide();
}
