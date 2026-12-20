// The page that shows the summary of a collection: in a frame of tapeshelf, and from a tape,
// opened as a file, perhaps in decades. docs/exporters.md, "A view", says what it gets and
// what it has to do.
//
// So there is nothing here that a browser of some years ago does not know, and nothing but
// files beside this one. All texts come from somebody else and are only ever set as text.
//
// There can be 200,000 entries. Only those in sight and a little more are elements of the
// page. Every row has the same height, so the place of each entry is known.
"use strict";
(function () {

	const $ = (id) => document.getElementById(id);

	let data = null;
	let entries = []; // by title
	let shown = []; // of entries, those that the search and the menus leave
	let opened = null; // the entry that somebody has chosen
	let asGrid = true;

	// add appends an element with a text. What else it has is set as properties.
	function add(to, name, className, text) {
		const e = document.createElement(name);
		if (className) e.className = className;
		if (text !== undefined) e.textContent = text;
		to.appendChild(e);
		return e;
	}
	function empty(e) { while (e.firstChild) e.removeChild(e.firstChild); }
	function count(n) { return String(n).replace(/\B(?=(\d{3})+$)/g, ","); }
	function nounOf(n) { return count(n) + " " + (n === 1 ? data.entry.one : data.entry.many); }
	function listOf(value) { return value === undefined || value === null ? [] : Array.isArray(value) ? value : [value]; }
	function valueOf(e, field) { return Object.prototype.hasOwnProperty.call(e.fields || {}, field.name) ? e.fields[field.name] : undefined; }
	function fieldOf(e, field) { return listOf(valueOf(e, field)).map(String); }

	// Search.

	// plain is the same table as in internal/catalog/fold.go, so that the search finds here what
	// it finds in tapeshelf. A test compares the two.
	const plain = {
		"æ": "ae", "œ": "oe", "ß": "ss", "þ": "th", "ł": "l", "đ": "d", "ð": "d", "ø": "o", "ħ": "h", "ı": "i", "ŋ": "n", "ŧ": "t", "ς": "σ",
		"‘": "'", "’": "'", "“": "\"", "”": "\"", "„": "\"", "‐": "-", "–": "-", "—": "-", "−": "-",
	};
	const plainOnes = new RegExp("[" + Object.keys(plain).join("") + "]", "g");
	// fold returns a text in small letters and without accents.
	function fold(text) {
		if (/^[ -~\n]*$/.test(text)) return text.toLowerCase();
		return text.normalize("NFKD").replace(/\p{Mn}/gu, "").toLowerCase().replace(plainOnes, (one) => plain[one]);
	}
	const texts = new Map(); // the folded text of an entry
	function textOf(e) {
		let text = texts.get(e);
		if (text === undefined) {
			const all = [e.title, e.subtitle || "", e.year || "", e.description || ""].concat(e.tags || []);
			for (const name in e.fields || {}) all.push.apply(all, listOf(e.fields[name]));
			text = fold(all.join("\n"));
			texts.set(e, text);
		}
		return text;
	}
	// Folding many entries takes a second, so it begins before somebody types.
	function foldSome(from) {
		const until = Date.now() + 15;
		while (from < entries.length && Date.now() < until) textOf(entries[from++]);
		if (from < entries.length) setTimeout(() => foldSome(from), 15);
	}

	const menus = []; // each with its select and has(entry, value)
	let typing;
	function find() {
		clearTimeout(typing); // or the same search would come again and scroll to the top
		const query = $("search").value.trim();
		const words = fold(query).split(/\s+/).filter(Boolean);
		const chosen = menus.filter((m) => m.select.value !== "");
		shown = entries.filter((e) => chosen.every((m) => m.has(e, m.select.value)) && (!words.length || words.every((w) => textOf(e).indexOf(w) >= 0)));
		const all = !words.length && !chosen.length;
		$("count").textContent = all ? nounOf(entries.length) : count(shown.length) + " of " + nounOf(entries.length);
		$("how").textContent = words.length ? "with “" + query + "” · by title" : "by title";
		$("all").hidden = all;
		clear();
		if (window.scrollY > top()) window.scrollTo(0, top());
		layout();
	}
	function findSoon() {
		clearTimeout(typing);
		typing = setTimeout(find, 150);
	}

	// menu adds one for a field, or for the tapes.
	function menu(label, values, has) {
		const field = add($("filters"), "label", "field", label);
		const select = add(field, "select");
		add(select, "option", "", "All").value = "";
		for (const v of values) {
			const option = add(select, "option", "", v.text);
			option.value = v.value;
		}
		select.onchange = find;
		menus.push({ select: select, has: has });
	}
	function addMenus() {
		for (const field of data.fields || []) {
			if (!field.filter) continue;
			const values = new Set();
			for (const e of entries) for (const v of fieldOf(e, field)) values.add(v);
			if (values.size === 0) continue;
			menu(field.label || field.name, Array.from(values).sort(byText).map((v) => ({ value: "=" + v, text: v })),
				(e, value) => fieldOf(e, field).indexOf(value.slice(1)) >= 0);
		}
		const tapes = new Map();
		let none = false;
		for (const e of entries) {
			for (const t of e.tapes || []) tapes.set(t.id, t.name);
			none = none || !(e.tapes || []).length;
		}
		if (data.tape || tapes.size < 2) return;
		const values = Array.from(tapes.keys()).sort(byText).map((id) => ({ value: "=" + id, text: id + " " + tapes.get(id) }));
		if (none) values.push({ value: "none", text: "On no tape" });
		menu("Tape", values, (e, value) => value === "none" ? !(e.tapes || []).length : (e.tapes || []).some((t) => "=" + t.id === value));
	}

	const collator = new Intl.Collator(undefined, { numeric: true });
	const byText = collator.compare;

	// Pictures.

	const loaded = new Map(); // the pictures by the name of their file; the last one used is last
	const loading = new Map(); // "now", "failed", or "later" and then "due" for once more, by the name of the file
	const pauses = new Map(); // how many seconds "later" is, by the name of the file
	const maxLoaded = 6; // files, of about 20 MB each

	window.tapeshelfPictures = function (file, pictures) { loaded.set(file, pictures); };

	// pictureOf returns an address, "" if there is none, or null if nobody knows yet.
	function pictureOf(e) {
		const p = e.picture;
		if (!p) return "";
		const file = loaded.get(p.file);
		if (!file) return loading.get(p.file) === "failed" ? "" : null;
		loaded.delete(p.file);
		loaded.set(p.file, file);
		const address = file[p.id];
		return typeof address === "string" && address.indexOf("data:image/") === 0 ? address : "";
	}
	// lacks says whether the file of a picture is there without it. In tapeshelf, the picture may
	// still be made. On a tape, nothing changes any more.
	function lacks(e) {
		const file = e.picture && loaded.get(e.picture.file);
		return Boolean(file) && !file[e.picture.id] && location.protocol !== "file:";
	}
	// cover fills in the picture of an entry, or its title if there is none.
	function cover(place, e) {
		const address = pictureOf(e);
		place.entry = address === null || lacks(e) ? e : null; // what is still to be done
		empty(place);
		place.classList.remove("cover--title");
		const noPicture = () => { empty(place); place.textContent = e.title; place.classList.add("cover--title"); };
		if (address) {
			const img = add(place, "img");
			img.alt = "";
			img.decoding = "async";
			img.onerror = noPicture;
			img.src = address;
		} else if (address === "") noPicture();
	}
	function load(file) {
		const script = document.createElement("script");
		loading.set(file, "now");
		const done = (how) => () => {
			document.head.removeChild(script);
			if (how || !loaded.has(file)) loading.set(file, "failed"); else loading.delete(file);
			for (const place of document.querySelectorAll(".cover")) if (place.entry) cover(place, place.entry);
			for (const old of Array.from(loaded.keys())) if (loaded.size > maxLoaded) loaded.delete(old);
			loadPictures();
		};
		script.onload = done("");
		script.onerror = done("failed");
		script.src = file;
		document.head.appendChild(script);
	}
	// later has a file loaded once more. Each time it takes twice as long, because a picture that
	// cannot be made looks the same.
	function later(file) {
		const pause = pauses.get(file) || 5;
		pauses.set(file, Math.min(2 * pause, 300));
		loading.set(file, "later");
		setTimeout(() => {
			if (loading.get(file) === "later") loading.set(file, "due");
			loadPictures();
		}, 1000 * pause);
	}
	// loadPictures asks for the files of what is in sight, two at a time.
	function loadPictures() {
		let now = 0;
		loading.forEach((how) => { if (how === "now") now++; });
		for (const place of document.querySelectorAll(".cover")) {
			if (now >= 2) return;
			if (!place.entry) continue;
			const box = place.getBoundingClientRect();
			if (box.bottom < 0 || box.top > window.innerHeight) continue;
			const file = place.entry.picture.file, how = loading.get(file), there = loaded.has(file);
			if (!/^pictures-[0-9]+\.js$/.test(file) || how === "now" || how === "failed" || (there && how === "later")) continue;
			if (there && how !== "due") {
				later(file);
				continue;
			}
			load(file);
			now++;
		}
	}
	let settled;
	function loadSoon() {
		clearTimeout(settled);
		settled = setTimeout(loadPictures, 100);
	}

	// The grid and the list.

	const gapX = 14, gapY = 18, narrowest = 130; // pixels
	const highest = 15e6; // no browser can show a page that is much higher
	let columns = 1, rowHeight = 0, rows = 0; // rows that can be shown
	let body = null; // the list of the grid, or the body of the table
	const made = new Map(); // the elements of the entries in sight, by their place in shown

	function top() { return $("entries").getBoundingClientRect().top + window.scrollY; }
	function within() { return Math.min(shown.length, rows * columns); }

	function clear() {
		made.clear();
		empty($("entries"));
		body = null;
	}

	// layout measures again, and leaves the entry at the place anchor where it is on the screen.
	function layout(anchor) {
		const before = anchor === undefined || !rowHeight ? 0 : top() + rowTop(anchor) - window.scrollY;
		const focused = focusedPlace();
		clear();
		if (asGrid) startGrid(); else startList();
		rows = Math.min(Math.ceil(shown.length / columns), Math.floor(highest / rowHeight));
		if (asGrid) body.style.height = Math.max(0, rows * rowHeight - gapY) + "px";
		$("end").hidden = shown.length > 0 && within() === shown.length;
		$("end").textContent = shown.length === 0 ? "Nothing was found." : "These are the first " + count(within()) + ". Search for the others.";
		if (anchor !== undefined) window.scrollTo(0, top() + rowTop(anchor) - before);
		draw();
		loadPictures();
		if (focused >= 0) focusOn(focused);
	}
	function rowTop(place) { return Math.floor(place / columns) * rowHeight; }

	function startGrid() {
		body = add($("entries"), "ul", "grid");
		body.setAttribute("role", "list");
		const width = body.clientWidth;
		columns = Math.max(1, Math.floor((width + gapX) / (narrowest + gapX)));
		const longest = { title: "Wide title ".repeat(20), subtitle: "X", year: 2000, tapes: [{ id: "T001", name: "" }], on_nas: !entries.some((e) => e.on_nas === false) };
		const sample = tile(longest, -1);
		sample.style.width = tileWidth() + "px";
		body.appendChild(sample);
		rowHeight = Math.ceil(sample.getBoundingClientRect().height) + gapY;
		body.removeChild(sample);
	}
	function tileWidth() { return (body.clientWidth - gapX * (columns - 1)) / columns; }

	function startList() {
		const box = add($("entries"), "div", "table");
		const table = add(box, "table");
		const cols = columnsOfList(), group = add(table, "colgroup");
		add(group, "col");
		const head = add(add(table, "thead"), "tr");
		add(head, "th", "", data.entry.one.charAt(0).toUpperCase() + data.entry.one.slice(1)).scope = "col";
		for (const c of cols) {
			add(group, "col", c.number ? "narrow" : "wide");
			add(head, "th", c.number ? "right" : "", c.label).scope = "col";
		}
		table.style.minWidth = 220 + 110 * cols.length + "px";
		table.setAttribute("aria-rowcount", shown.length + 1);
		body = add(table, "tbody");
		columns = 1;
		const sample = row({ title: "X", subtitle: "X" }, 0);
		body.appendChild(sample);
		rowHeight = sample.getBoundingClientRect().height;
		body.removeChild(sample);
	}

	let listColumns = null;
	// columnsOfList are the fields that are not only a detail, and the year if an entry has one.
	function columnsOfList() {
		if (listColumns) return listColumns;
		listColumns = [];
		const take = (label, of) => {
			let some = false, number = true;
			for (const e of entries) {
				const value = of(e);
				if (value === undefined || value === null || value === "") continue;
				some = true;
				number = number && typeof value === "number";
			}
			if (some) listColumns.push({ label: label, of: of, number: number });
		};
		for (const f of data.fields || []) if (!f.detail) take(f.label || f.name, (e) => valueOf(e, f));
		take("Year", (e) => e.year);
		return listColumns;
	}

	function title(to, e) {
		const button = add(to, "button", "title", e.title);
		button.type = "button";
		button.title = e.title;
		return button;
	}

	function tile(e, place) {
		const item = document.createElement("li");
		item.setAttribute("aria-setsize", shown.length);
		item.setAttribute("aria-posinset", place + 1);
		const button = add(item, "button", "tile");
		button.type = "button";
		cover(add(button, "span", "cover"), e);
		button.firstChild.setAttribute("aria-hidden", "true"); // the title follows
		add(button, "span", "tile-title", e.title).title = e.title;
		if (e.subtitle) add(button, "span", "tile-sub", e.subtitle);
		const facts = add(button, "span", "facts");
		if (!data.tape) tapeMark(facts, e);
		if (e.year) add(facts, "span", "small", String(e.year));
		if (!data.tape && e.on_nas === false) add(facts, "span", "pill pill--gone", "deleted from NAS");
		return item;
	}
	function tapeMark(to, e) {
		const tapes = e.tapes || [];
		if (tapes.length) {
			add(to, "span", "number", tapes[0].id);
			if (tapes.length > 1) add(to, "span", "small", "+" + (tapes.length - 1));
		} else if (e.on_nas !== false) add(to, "span", "pill pill--waits", "not on tape yet");
	}

	function row(e, place) {
		const tr = document.createElement("tr");
		tr.setAttribute("aria-rowindex", place + 2);
		const first = add(tr, "th");
		first.scope = "row";
		title(first, e);
		add(first, "span", "small", e.subtitle || "\u00a0");
		for (const c of columnsOfList()) {
			const text = listOf(c.of(e)).join(", ");
			add(tr, "td", c.number ? "right" : "", text).title = text;
		}
		return tr;
	}

	// draw makes the elements in sight, and those of one window above and below.
	function draw() {
		if (!body) return;
		const height = window.innerHeight, from = window.scrollY - top();
		const first = Math.max(0, Math.floor((from - height) / rowHeight) * columns);
		const last = Math.min(within(), Math.ceil((from + 2 * height) / rowHeight) * columns);
		const places = [];
		for (let i = first; i < last; i++) places.push(i);
		// What has the focus stays, or the keyboard would begin at the top again.
		const focused = focusedPlace();
		if (focused >= 0 && focused < first) places.unshift(focused);
		if (focused >= last) places.push(focused);

		const wanted = new Set(places);
		made.forEach((element, place) => {
			if (wanted.has(place)) return;
			body.removeChild(element);
			made.delete(place);
		});
		if (!asGrid) for (const gap of body.querySelectorAll(".gap")) body.removeChild(gap);
		const width = asGrid ? tileWidth() : 0;
		let next = body.firstChild, after = 0;
		for (const place of places) {
			if (!asGrid && place > after) body.insertBefore(gapOf(place - after), next);
			after = place + 1;
			const there = made.get(place);
			if (there) {
				next = there.nextSibling;
				continue;
			}
			const element = asGrid ? tile(shown[place], place) : row(shown[place], place);
			element.place = place;
			if (asGrid) {
				element.style.width = width + "px";
				element.style.top = rowTop(place) + "px";
				element.style.left = (place % columns) * (width + gapX) + "px";
			}
			mark(element);
			made.set(place, element);
			body.insertBefore(element, next);
		}
		if (!asGrid && after < within()) body.appendChild(gapOf(within() - after));
		loadSoon();
	}
	function gapOf(n) {
		const tr = document.createElement("tr");
		tr.className = "gap";
		tr.setAttribute("aria-hidden", "true");
		const td = add(tr, "td");
		td.colSpan = columnsOfList().length + 1;
		td.style.height = n * rowHeight + "px";
		return tr;
	}
	function mark(element) {
		const target = asGrid ? element.firstChild : element;
		if (shown[element.place] === opened) target.setAttribute("aria-current", "true"); else target.removeAttribute("aria-current");
	}

	function placeOf(element) {
		while (element && element !== document) {
			if (element.place !== undefined) return element.place;
			element = element.parentNode;
		}
		return -1;
	}
	function focusedPlace() { return body && body.contains(document.activeElement) ? placeOf(document.activeElement) : -1; }

	// focusOn scrolls to an entry if it is not in sight, and gives it the focus.
	function focusOn(place) {
		const at = top() + rowTop(place);
		if (at < window.scrollY) window.scrollTo(0, at - gapY);
		else if (at + rowHeight > window.scrollY + window.innerHeight) window.scrollTo(0, at + rowHeight - window.innerHeight);
		draw();
		const element = made.get(place);
		if (element) element.querySelector("button").focus({ preventScroll: true });
	}

	// One entry.

	function choose(place) {
		const e = shown[place];
		parent.postMessage({ type: "tapeshelf-summary-open", path: e.path }, "*");
		opened = e;
		made.forEach(mark);
		if (data.panel === true) return; // the page around this one shows it
		show(e);
		layout(place);
		$("entry-title").focus({ preventScroll: true });
	}
	function close() {
		const place = shown.indexOf(opened);
		opened = null;
		$("entry").hidden = true;
		document.body.classList.remove("opened");
		if (place >= 0 && place < within()) {
			layout(place);
			focusOn(place);
		} else {
			layout();
			$("search").focus();
		}
	}

	function show(e) {
		const to = $("entry");
		empty(to);
		to.hidden = false;
		to.scrollTop = 0;
		document.body.classList.add("opened");

		const head = add(to, "div", "entry-head");
		if (pictureOf(e) !== "") cover(add(head, "div", "cover"), e);
		const name = add(head, "div", "entry-name");
		const heading = add(name, "h2", "", e.title);
		heading.id = "entry-title";
		heading.tabIndex = -1;
		const about = [e.subtitle, e.year].filter(Boolean).join(" · ");
		if (about) add(name, "div", "small", about);
		const x = add(head, "button", "close", "×");
		x.type = "button";
		x.setAttribute("aria-label", "Close");
		x.onclick = close;

		if (e.description) add(to, "p", "description", e.description);
		if ((e.tags || []).length) {
			const tags = add(to, "ul", "tags");
			for (const tag of e.tags) add(tags, "li", "pill", tag);
		}
		const facts = document.createElement("dl");
		for (const field of data.fields || []) {
			const value = fieldOf(e, field).join(", ");
			if (!value) continue;
			add(facts, "dt", "", field.label || field.name);
			add(facts, "dd", "", value);
		}
		for (const label in e.links || {}) {
			const address = e.links[label];
			if (!/^https?:\/\//i.test(address)) continue;
			add(facts, "dt", "", label);
			const a = add(add(facts, "dd"), "a", "", address);
			a.href = address;
			a.target = "_blank";
			a.rel = "noopener noreferrer";
		}
		if (facts.firstChild) to.appendChild(facts);
		where(add(to, "div", "where"), e);
		loadSoon();
	}
	// where says which tapes have the files, and under which path.
	function where(to, e) {
		const tapes = e.tapes || [];
		add(to, "b", "", data.tape ? "On this tape" : tapes.length ? "On tape" : e.on_nas === false ? "On no tape that is left" : "Not on tape yet");
		for (const t of tapes) {
			const line = add(to, "span");
			add(line, "span", "number", t.id);
			line.appendChild(document.createTextNode(" " + t.name));
		}
		if (!data.tape && e.on_nas === false) add(add(to, "span"), "span", "pill pill--gone", "deleted from NAS");
		if (!data.tape && e.kept && tapes.length) {
			add(to, "span", "", "The exporter no longer lists it. The entry stays because " + tapes.map((t) => t.id).join(" and ") + (tapes.length > 1 ? " have" : " has") + " the files.");
		}
		add(to, "code", "", e.path);
		if (data.tape) add(to, "span", "small", "_tapeshelf/README.txt on this tape says how to copy the files back.");
		else if (!tapes.length && e.on_nas !== false) add(to, "span", "small", "So far it is only on the NAS.");
	}

	// The beginning.

	window.tapeshelfSummary = function (summary) { data = summary; };

	function setView(grid) {
		asGrid = grid;
		$("as-grid").setAttribute("aria-pressed", String(grid));
		$("as-list").setAttribute("aria-pressed", String(!grid));
	}
	function queryOfAddress() {
		for (const part of location.hash.slice(1).split("&")) {
			if (part.indexOf("q=") !== 0) continue;
			try { return decodeURIComponent(part.slice(2)); } catch (e) { return ""; }
		}
		return "";
	}

	function start() {
		if (!data || !Array.isArray(data.entries)) {
			$("state").textContent = "The entries could not be read, because the file data.js beside this page is missing or damaged. If you see this in tapeshelf, load the page again.";
			return;
		}
		data.entry = data.entry || { one: "entry", many: "entries" };
		const keys = new Map();
		for (const e of data.entries) keys.set(e, e.title.replace(/^the\s+/i, ""));
		entries = data.entries.slice().sort((a, b) => byText(keys.get(a), keys.get(b)) || (a.path < b.path ? -1 : 1));

		const collection = data.collection ? data.collection.name : "";
		document.title = data.tape ? data.tape.id + " · " + data.tape.name : collection + " · Summary";
		if (data.tape) {
			$("tape").hidden = false;
			$("tape-number").textContent = data.tape.id;
			$("tape-name").textContent = data.tape.name;
			const day = new Date(data.generated_at);
			$("tape-sub").textContent = nounOf(entries.length) + " on this tape · from the exporter " + data.exporter.name +
				(isNaN(day) ? "" : ", " + day.toLocaleDateString("en-US", { month: "short", day: "numeric", year: "numeric" }));
		}
		$("state").hidden = true;
		$("main").hidden = false;
		addMenus();
		let pictures = 0;
		for (const e of entries) if (e.picture) pictures++;
		setView(entries.length > 0 && pictures * 2 >= entries.length);
		$("search").value = queryOfAddress();
		find();
		setTimeout(() => foldSome(0), 50);
	}

	$("search").oninput = findSoon;
	$("search").onkeydown = (e) => { if (e.key === "Enter") find(); };
	$("all").onclick = () => {
		$("search").value = "";
		for (const m of menus) m.select.value = "";
		find();
		$("search").focus(); // the button is gone
	};
	$("as-grid").onclick = () => change(true);
	$("as-list").onclick = () => change(false);
	function change(grid) {
		if (grid === asGrid) return;
		setView(grid);
		rowHeight = 0;
		layout();
	}

	$("entries").onclick = (e) => {
		const place = placeOf(e.target);
		// A text in the list that was selected is not a click.
		if (place >= 0 && (e.target.closest("button") || String(window.getSelection()) === "")) choose(place);
	};
	$("entries").onkeydown = (e) => {
		const place = focusedPlace();
		if (place < 0 || e.ctrlKey || e.metaKey || e.altKey || e.shiftKey) return;
		const step = { ArrowLeft: asGrid ? -1 : 0, ArrowRight: asGrid ? 1 : 0, ArrowUp: -columns, ArrowDown: columns, Home: -place, End: within() - 1 - place }[e.key];
		if (!step) return;
		e.preventDefault();
		if (place + step >= 0 && place + step < within()) focusOn(place + step);
	};
	document.addEventListener("keydown", (e) => { if (e.key === "Escape" && opened && !$("entry").hidden) close(); });

	let drawing = false;
	window.addEventListener("scroll", () => {
		if (drawing) return;
		drawing = true;
		requestAnimationFrame(() => { drawing = false; draw(); });
	}, { passive: true });
	let width = window.innerWidth;
	window.addEventListener("resize", () => {
		if (!data || !body) return;
		// The bars of a browser on a phone change the height all the time.
		if (window.innerWidth === width) { draw(); return; }
		width = window.innerWidth;
		layout(Math.min(Math.max(0, Math.floor((window.scrollY - top()) / rowHeight)) * columns, Math.max(0, within() - 1)));
	});
	window.addEventListener("hashchange", () => {
		if (!data) return;
		$("search").value = queryOfAddress();
		find();
	});
	// Then data.js has run, or could not be loaded.
	document.addEventListener("DOMContentLoaded", start);
})();
