// The photos of a collection by month, for tens of thousands of them. It loads the photos
// of a month when they come near the window, and only what is near the window is in the
// document.
//
// It is one file without any other script, because the same file is on every tape with
// photos, next to a page that somebody opens without tapeshelf. So it knows no address of
// its own, and works from file://, where a page cannot load anything with fetch.
//
// The page has an element that it fills, and whoever makes the page says where the photos
// come from:
//
//   <div data-photogrid data-months="…" data-photos="…">
//
// starts by itself and loads JSON from these two addresses: pages of MonthBucket and of
// Photo, as in "Photos and previews" in docs/api.md. They get ?tape=, ?q= and ?cursor=, and
// the second one also ?month= and ?limit=. The address of a picture may be relative to the
// page with its photo.
//
//   <div data-photogrid>
//     <script type="application/json">{"photos": […], …}</script>
//
// has everything in the page, such as the one on a tape. "photos" is a list of
// {month, tape, previews, items: [Photo, …]}, the newest month first. An address of a
// picture is relative to the page, or a data: URL.
//
//   photogrid(element, {months: async (filter) => […], photos: async (request) => ({items, next_cursor})})
//
// is for anything else. filter has tape and q, request also month, cursor, limit and
// signal. An error with the status 409 means that the photos of the month have changed
// since the first page. The answer of photogrid is an object with refresh(), which loads
// what has changed. It does so a moment later while somebody scrolls, and not all the time,
// so it can be called after every event. The preview of a photo can have, in place of url, a
// function load(wanted), which returns the address later. The grid forgets that address with
// the picture. wanted() says whether somebody still wants to see it.
//
// The element gets an event "photogrid:selected" when the selection changes. Its detail has
// the ids of the photos, without those of whole months.
//
// The JSON in the page can also have these, in each of the three cases:
//   tapes   [{id, name, place}], for the names in the headings and in the filter
//   texts   what to write in place of the English texts below
//   root    the folder that is left out in front of the paths of folders
//   names   true to write the name of each file on its picture
//
// Around the element with data-photogrid-page, or else in the document, these are used if
// they are there: a <form data-photogrid-filter> with fields named at, tape, q and size, a
// place [data-photogrid-selection] for what is selected, and a button in
// [data-photogrid-load="T003"], which the button in the grid presses. While there is an element
// with data-photogrid-coming, previews are still being made, and months in which some are missing say so.
//
// If that place has a <form data-photogrid-restore>, whole months can be selected too: in the
// heading of a month, and by year in [data-photogrid-whole], which has a list and a button.
// Such a month is one entry and not its photos, so nobody has to load them. The form gets the
// selection in the fields photos, file and picked; the package web/pages/files reads them. The
// selection then stays while the tab of the browser is open.
//
// Of a MonthBucket it reads month, tape, files, size_bytes, version, previews and previews_tape.
// Of a Photo it reads day, file.id, file.path, file.size_bytes, file.modified_at,
// file.nas_status, file.meta.taken_at, file.meta.duration_seconds, preview.url and
// preview.available. Only file.id and file.path must be there.
"use strict";
(() => {
	const TEXTS = {
		undated: "Without a date",
		tape: "{tape} · {name}",
		on_no_tape: "not on tape yet",
		only_on_nas: "still only on the NAS",
		waits: "",
		file: "1 file",
		files: "{n} files",
		in_month: "{files}, {n} selected",
		show_all: "Show all {n}",
		show_fewer: "Show fewer",
		on_tape: "These previews are only on {tape}.",
		maybe_on_tape: "{tape} may have the previews of photos that are gone from the NAS.",
		no_previews: "no previews yet",
		previews_coming: "previews still to come",
		load: "Load from {tape}",
		loading: "Loading …",
		failed: "The photos could not be loaded.",
		again: "Try again",
		nothing: "No photo fits the filter.",
		video: "video",
		gone: "not on the NAS any more",
		none_selected: "Nothing selected",
		selected: "{n} selected",
		tape_label: "Tape",
		folder_label: "Folder",
		folders: "{n} folders",
		at: "at {place}",
		nas_note: "{n} of them are on no tape yet. They are on the NAS, so there is nothing to restore.",
		nas_note_one: "1 of them is on no tape yet. It is on the NAS, so there is nothing to restore.",
		restore_one: "Restore 1 file",
		restore: "Restore {n} files",
		announce: "{n} selected, {size}, on {tapes}.",
		select_all: "Select all",
		unselect_all: "Unselect all",
		everything: "Everything shown",
		select_files: "Select {files}",
		unselect_files: "Unselect {files}",
		months_label: "Months",
		months: "{n} whole months",
		to: "{first} to {last}",
	};

	// Pixels. app.css has the rest of the looks in the block "Photos".
	const GAP = 6; // between two pictures
	const SPACE = 18; // between two months
	const HEAD = matchMedia("(pointer: coarse)").matches ? 44 : 30; // the heading of a month; a thumb needs more
	const HEAD_NARROW = 48; // it has two lines
	const NOTE = 48; // the line about previews that are only on a tape
	const NOTE_NARROW = 92;
	const NARROW = 560;
	const SMALLEST = { small: 56, medium: 84, large: 150 }; // the sides of the pictures

	const ABOVE = 12; // what stays free above a month at the top of the window

	const FOLDED = 16; // about as many photos of a month are there before "Show all"
	const FIRST_PAGE = 60; // enough for them in each size of the grid
	const PAGE = 500;
	const REQUESTS = 4; // at the same time
	const ONE_BY_ONE = 40; // more selected photos go into one field

	// Milliseconds between two refreshes, after the last movement before one, and the longest
	// that movement can hold one back.
	const REFRESH = 5000, STILL = 1000, LATEST = 30000;

	const fill = (text, values) => text.replace(/\{(\w+)\}/g, (_, name) => values[name] ?? "");
	const count = new Intl.NumberFormat("en-US");
	const monthName = new Intl.DateTimeFormat("en-US", { month: "long", year: "numeric", timeZone: "UTC" });
	const dayName = new Intl.DateTimeFormat("en-US", { month: "short", day: "numeric", year: "numeric", timeZone: "UTC" });

	// size writes the same as format.Bytes. The grid also has to work on a tape, so it
	// cannot leave that to the server. TestPhotoGridWritesSizes compares the two.
	function size(n) {
		const digits = (unit) => (n < unit * 9.95 ? (n / unit).toFixed(1) : String(Math.round(n / unit)));
		if (n < 1e3) return n + " B";
		if (n < 999.5e3) return digits(1e3) + " KB";
		if (n < 999.5e6) return digits(1e6) + " MB";
		if (n < 999.5e9) return digits(1e9) + " GB";
		if (n < 9.995e12) return (n / 1e12).toFixed(2) + " TB";
		return (n / 1e12).toFixed(1) + " TB";
	}

	const length = (seconds) => Math.floor(seconds / 60) + ":" + String(Math.floor(seconds % 60)).padStart(2, "0");
	const plain = (text) => text.toLowerCase().normalize("NFD").replace(/\p{M}/gu, "").replaceAll("ł", "l").replaceAll("ß", "ss");
	const keyOf = (month, tape) => month + "/" + (tape || "none");
	const monthAfter = (month) => {
		const [year, number] = month.split("-").map(Number);
		return new Date(Date.UTC(year, number)).toISOString().slice(0, 7);
	};

	// pick writes many ids in one short text: each as the distance from the one before it, and
	// how often a distance of 1 follows. readPicked in web/pages/files reads it.
	function pick(ids) {
		const parts = [];
		let before = 0, run = 0;
		const end = () => {
			if (run) parts.push(run > 1 ? "1-" + run.toString(36) : "1");
			run = 0;
		};
		for (const id of [...ids].sort((a, b) => a - b)) {
			if (id - before === 1) run++;
			else {
				end();
				parts.push((id - before).toString(36));
			}
			before = id;
		}
		end();
		return parts.join(".");
	}

	// set changes only what is different, so that a screen reader does not read it again.
	function set(element, text) {
		if (element.textContent !== text) element.textContent = text;
	}
	function create(tag, className, text) {
		const element = document.createElement(tag);
		if (className) element.className = className;
		if (text !== undefined) element.textContent = text;
		return element;
	}

	// fromServer loads JSON from two addresses.
	function fromServer(months, photos) {
		const ask = async (address, parameters, signal) => {
			const url = new URL(address, document.baseURI);
			for (const [name, value] of Object.entries(parameters)) {
				if (value) url.searchParams.set(name, value);
			}
			const answer = await fetch(url, { signal, headers: { Accept: "application/json" } });
			if (!answer.ok) throw Object.assign(new Error(url.pathname + ": status " + answer.status), { status: answer.status });
			return [await answer.json(), answer.url];
		};
		return {
			// With a text, the server counts a part of the files for each page.
			months: async ({ tape, q, signal }) => {
				const sums = new Map();
				let cursor = null;
				do {
					const [page] = await ask(months, { tape, q, cursor }, signal);
					for (const bucket of page.items) {
						const key = keyOf(bucket.month, bucket.tape), sum = sums.get(key);
						if (!sum) {
							sums.set(key, bucket);
							continue;
						}
						sum.files += bucket.files;
						sum.size_bytes += bucket.size_bytes;
						if (sum.previews === "none" || bucket.previews === "local") sum.previews = bucket.previews;
						sum.previews_tape ||= bucket.previews_tape;
					}
					cursor = page.next_cursor;
				} while (cursor);
				const order = (a, b) => (a < b ? -1 : a > b ? 1 : 0);
				return [...sums.values()].sort((a, b) => order(b.month, a.month) || order(a.tape, b.tape));
			},
			photos: async ({ month, tape, q, cursor, limit, signal }) => {
				const [page, base] = await ask(photos, { month, tape, q, cursor, limit }, signal);
				for (const { preview } of page.items) {
					if (preview?.url) preview.url = new URL(preview.url, base).href;
				}
				return page;
			},
		};
	}

	// fromPage has everything already. It finds a file as the search of tapeshelf does: each
	// word is somewhere in the path, and accents and capital letters do not count.
	function fromPage(all) {
		const fitting = ({ tape, q }) => {
			const words = plain(q || "").split(/\s+/).filter(Boolean);
			return all
				.filter((one) => !tape || tape === (one.tape || "none"))
				.map((one) => ({
					...one,
					items: words.length ? one.items.filter(({ file }) => words.every((word) => plain(file.path).includes(word))) : one.items,
				}))
				.filter((one) => one.items.length > 0);
		};
		return {
			months: (filter) => fitting(filter).map(({ month, tape, previews, items }) => ({ month, tape, previews: previews || "local", files: items.length })),
			photos: ({ month, tape, q, cursor, limit }) => {
				const from = Number(cursor || 0);
				const items = fitting({ tape, q }).find((one) => one.month === month)?.items ?? [];
				return { items: items.slice(from, from + limit), next_cursor: from + limit < items.length ? String(from + limit) : null };
			},
		};
	}

	function photogrid(root, loader) {
		const inPage = root.querySelector('script[type="application/json"]');
		const data = inPage ? JSON.parse(inPage.textContent) : {};
		loader ??= root.dataset.months ? fromServer(root.dataset.months, root.dataset.photos) : fromPage(data.photos ?? []);
		const texts = { ...TEXTS, ...data.texts };
		const tapes = new Map((data.tapes ?? []).map((tape) => [tape.id, tape]));
		const page = root.closest("[data-photogrid-page]") ?? document;
		const form = page.querySelector("[data-photogrid-filter]");
		const panel = page.querySelector("[data-photogrid-selection]");
		const fields = form?.elements ?? {};
		const restoreForm = panel?.querySelector("form[data-photogrid-restore]"); // without it, only single photos can be selected
		const wholes = restoreForm && page.querySelector("[data-photogrid-whole]");

		const canvas = create("div", "photogrid-canvas");
		const message = create("div", "photogrid-message");
		const says = create("p", "visually-hidden");
		says.setAttribute("role", "status");
		root.replaceChildren(...(inPage ? [inPage] : []), says, message, canvas);
		root.classList.toggle("photogrid--names", data.names === true);

		let view = viewOfForm();
		let buckets = []; // of the months, the newest first
		let sections = []; // what is shown: a month, or several whose previews are only on tape
		let loaded = new Map(); // what there is of each bucket: {items, next, busy, failed, stale}
		let opened = new Set(); // the buckets of which all photos are shown
		let unfolded = new Set(); // those that are not put together with others any more
		const chosen = new Map(); // the selected photos by their id: {key, tape, path, size}
		const whole = new Map(); // the selected months by their key: {month, tape, files, size, except}, where except has the sizes of photos by their id
		const monthsOn = new Map(); // all months of a tape, the oldest first
		let cursor = null; // the photo for the keyboard: {key, index}
		let columns = 1, side = 1, head = HEAD, note = NOTE, width = 0;
		let requests = 0, counting = false, stop = new AbortController();
		let moved = -STILL; // when somebody scrolled or did something the last time

		// What is shown, and where.

		function viewOfForm() {
			const value = (name) => fields[name]?.value.trim() ?? "";
			return { tape: value("tape"), q: value("q"), size: value("size") in SMALLEST ? value("size") : "medium" };
		}

		// fromTape returns the tape with the previews that a month does not have here, or "".
		function fromTape(bucket) {
			if (bucket.previews === "local") return "";
			return bucket.previews_tape || (bucket.previews === "on_tape" ? bucket.tape : "");
		}

		function build() {
			sections = [];
			let before = null;
			for (const bucket of buckets) {
				const key = keyOf(bucket.month, bucket.tape);
				const away = bucket.previews === "on_tape", from = fromTape(bucket);
				const folded = away && !view.q && !unfolded.has(key);
				const last = sections.at(-1);
				if (folded && last?.folded && last.tape === bucket.tape && last.from === from) {
					last.buckets.push(bucket);
					last.files += bucket.files;
				} else {
					const first = from && !folded && !(before && before.previews === bucket.previews && fromTape(before) === from && !last.folded);
					sections.push({ key, tape: bucket.tape, from, buckets: [bucket], files: bucket.files, folded, note: first });
				}
				before = bucket;
			}
		}

		// place computes where each month begins. Nothing is measured, so a month that nobody
		// has seen yet has its right height too.
		function place() {
			width = canvas.clientWidth;
			const smallest = SMALLEST[view.size];
			columns = Math.max(2, Math.floor((width + GAP) / (smallest + GAP)));
			side = (width - GAP * (columns - 1)) / columns;
			const narrow = width < NARROW;
			root.classList.toggle("photogrid--narrow", narrow);
			head = narrow ? HEAD_NARROW : HEAD;
			note = narrow ? NOTE_NARROW : NOTE;
			const few = columns * Math.max(2, Math.ceil(FOLDED / columns));
			let y = 0;
			for (const s of sections) {
				s.top = y;
				s.begin = head + (s.note ? note : 0);
				s.shown = s.folded ? Math.min(s.files, 2 * columns) : opened.has(s.key) ? s.files : Math.min(s.files, few);
				s.more = s.folded || s.files > few;
				s.rows = Math.ceil(s.shown / columns);
				const pictures = s.rows * (side + GAP) - GAP;
				s.height = s.begin + (s.folded ? Math.max(pictures, note) : pictures);
				y += s.height + SPACE;
			}
			canvas.style.height = Math.max(0, y - SPACE) + "px";
		}

		const topOfCanvas = () => canvas.getBoundingClientRect().top;
		// sectionAt returns the index of the month at a height.
		function sectionAt(y) {
			let low = 0, high = sections.length - 1;
			while (low < high) {
				const middle = (low + high + 1) >> 1;
				if (sections[middle].top <= y) low = middle;
				else high = middle - 1;
			}
			return low;
		}
		const bucketOf = (key) => buckets.find((b) => keyOf(b.month, b.tape) === key);
		const sectionOf = (key) => sections.find((s) => s.key === key);

		// draw brings the document up to date with the window. It leaves every element where it
		// is, so one with the focus keeps it, and stays also when it is far away.
		function draw() {
			const inWindow = -topOfCanvas();
			const margin = innerHeight / 2;
			const from = inWindow - margin, to = inWindow + innerHeight + margin;
			const focused = canvas.contains(document.activeElement) ? document.activeElement : null;
			const keep = focused && sectionOf(focused.closest(".photogrid-month").photogrid.key);

			const wanted = [];
			for (let i = sections.length ? sectionAt(from) : 0; i < sections.length && sections[i].top < to; i++) wanted.push(sections[i]);
			const far = keep && !wanted.includes(keep) ? keep : null;
			if (far) wanted.push(far);
			wanted.sort((a, b) => a.top - b.top);

			const tab = tabStop(wanted, inWindow);
			sync(canvas, wanted, (s) => s.key, createMonth, (element, s) => {
				element.photogrid = s;
				element.style.top = s.top + "px";
				element.style.height = s.height + "px";
				drawHead(element, s);
				const indices = [];
				if (s !== far) {
					const row = (y) => Math.floor((y - s.top - s.begin) / (side + GAP));
					const last = Math.min(s.shown, (row(to) + 1) * columns);
					for (let i = Math.max(0, row(from)) * columns; i < last; i++) indices.push(i);
				}
				const pinned = [s === keep ? focused.photogridIndex : undefined, tab?.key === s.key ? tab.index : undefined];
				for (const i of pinned) if (i < s.shown && !indices.includes(i)) indices.push(i);
				indices.sort((a, b) => a - b);
				drawPhotos(element, s, indices, tab);
			});
			follow(inWindow);
			for (const [key, state] of loaded) if (state.busy && !wanted.some((s) => s.key === key)) state.stop.abort();
			load(wanted);
		}

		// sync makes the children of an element the ones that are wanted, in their order. The
		// others go first, so that none of those that stay has to move.
		function sync(parent, wanted, name, make, update) {
			const there = new Map();
			const names = new Set(wanted.map(name));
			for (const child of [...parent.children]) {
				if (names.has(child.photogridName)) there.set(child.photogridName, child);
				else remove(child);
			}
			let next = parent.firstElementChild;
			for (const one of wanted) {
				let child = there.get(name(one));
				if (child) {
					next = child.nextElementSibling;
				} else {
					child = make(one);
					child.photogridName = name(one);
					parent.insertBefore(child, next);
				}
				update(child, one);
			}
		}

		function remove(element) {
			// The browser would go on loading pictures that nobody sees any more.
			for (const picture of element.querySelectorAll("img")) {
				if (!picture.complete) picture.removeAttribute("src");
			}
			element.remove();
		}

		let numbers = 0;
		function createMonth() {
			const element = create("section", "photogrid-month");
			const title = create("h2");
			title.id = "photogrid-month-" + ++numbers;
			const tape = create("span", "photogrid-tape");
			const files = create("span", "photogrid-files");
			const more = create("button", "photogrid-more");
			more.type = "button";
			const bar = create("div", "photogrid-head");
			const all = create("button", "photogrid-all");
			all.type = "button";
			all.hidden = true;
			bar.append(title, tape, files, all, more);
			const pictures = create("div", "photogrid-pictures");
			element.setAttribute("aria-labelledby", title.id);
			element.append(bar, pictures);
			element.parts = { title, tape, files, all, more, pictures };
			all.addEventListener("click", () => chooseAll(element.photogrid));
			more.addEventListener("click", () => toggleMonth(element.photogrid));
			return element;
		}

		function titleOf(s) {
			const first = s.buckets[0].month, last = s.buckets.at(-1).month;
			if (first === last) {
				const [year, month] = first.split("-").map(Number);
				return first ? monthName.format(Date.UTC(year, month - 1)) : texts.undated;
			}
			return last.slice(0, 4) === first.slice(0, 4) ? first.slice(0, 4) : last.slice(0, 4) + "–" + first.slice(0, 4);
		}
		const tapeText = (id) => (tapes.get(id)?.name ? fill(texts.tape, { tape: id, name: tapes.get(id).name }) : id);
		const filesText = (n) => (n === 1 ? texts.file : fill(texts.files, { n: count.format(n) }));

		function drawHead(element, s) {
			const { title, tape, files, all, more, pictures } = element.parts;
			set(title, titleOf(s));
			set(tape, s.tape ? tapeText(s.tape) : texts.on_no_tape);
			let text = filesText(s.files);
			const selected = countChosen(s.buckets);
			if (selected) text = fill(texts.in_month, { files: text, n: count.format(selected) });
			const none = s.buckets[0].previews === "none", items = loaded.get(s.key)?.items ?? [];
			if (page.querySelector("[data-photogrid-coming]")) {
				if (none || items.some((one) => one.preview?.available === "none")) text += " · " + texts.previews_coming;
			} else if (none && !items.some((one) => one.preview?.url || one.preview?.load)) text += " · " + texts.no_previews;
			if (!s.tape && texts.waits) text += " · " + texts.waits;
			set(files, text);
			all.hidden = !restoreForm || !s.tape || !s.buckets[0].month;
			if (!all.hidden) {
				set(all, selected >= s.files ? texts.unselect_all : texts.select_all);
				all.setAttribute("aria-label", all.textContent + ", " + title.textContent);
			}
			more.hidden = !s.more;
			const open = !s.folded && opened.has(s.key);
			set(more, open ? texts.show_fewer : fill(texts.show_all, { n: count.format(s.files) }));
			more.setAttribute("aria-label", more.textContent + ", " + title.textContent);
			more.ariaExpanded = String(open);
			let nas = element.querySelector(".photogrid-nas");
			if (!s.tape && !s.more && !nas) element.parts.all.before((nas = create("span", "photogrid-nas", texts.only_on_nas)));
			if (nas) nas.hidden = Boolean(s.tape) || s.more;
			pictures.style.top = s.begin + "px";

			let line = element.querySelector(".photogrid-note");
			if (!s.folded && !s.note) return line?.remove();
			if (!line) {
				line = create("div", "photogrid-note");
				line.append(create("p"));
				pictures.before(line);
			}
			// The button of the page can come or go while the month stays here.
			const real = () => page.querySelector(`[data-photogrid-load="${CSS.escape(element.photogrid.from)}"] button`);
			let button = line.querySelector("button");
			if (!real()) {
				button?.remove();
			} else {
				if (!button) {
					line.append((button = create("button", "btn")));
					button.type = "button";
					button.addEventListener("click", () => real()?.click());
				}
				set(button, fill(texts.load, { tape: s.from }));
			}
			set(line.firstChild, fill(s.buckets[0].previews === "on_tape" ? texts.on_tape : texts.maybe_on_tape, { tape: s.from }));
			line.style.top = head + "px";
			line.style.height = (s.folded ? s.height - head : note) + "px";
		}

		function drawPhotos(element, s, indices, tab) {
			const { title, pictures } = element.parts;
			if (s.folded) {
				// Empty places, so that it looks like a month. They are nothing to choose.
				pictures.removeAttribute("role");
				pictures.setAttribute("aria-hidden", "true");
				sync(pictures, indices, (i) => "empty-" + i, () => create("div", "photogrid-empty"), move);
				return;
			}
			pictures.removeAttribute("aria-hidden");
			pictures.setAttribute("role", "listbox");
			pictures.setAttribute("aria-multiselectable", "true");
			pictures.setAttribute("aria-label", title.textContent);
			const state = loaded.get(s.key);
			sync(pictures, indices, (i) => i, createPhoto, (tile, i) => {
				move(tile, i);
				tile.photogridIndex = i;
				tile.tabIndex = tab?.key === s.key && tab.index === i ? 0 : -1;
				tile.ariaPosInSet = String(i + 1);
				tile.ariaSetSize = String(s.files);
				drawPhoto(tile, state?.items[i], s.key);
			});
			let failed = element.querySelector(".photogrid-failed");
			if (!state?.failed) return failed?.remove();
			if (!failed) {
				failed = create("div", "photogrid-failed");
				const again = create("button", "btn", texts.again);
				again.type = "button";
				again.addEventListener("click", () => {
					const state = loaded.get(element.photogrid.key);
					if (state) state.failed = false;
					focusOn(element.photogrid.key, 0);
				});
				failed.append(create("p", "", texts.failed), again);
				failed.setAttribute("role", "alert");
				element.append(failed);
			}
			failed.style.top = s.begin + "px";
		}

		function move(tile, i) {
			tile.style.left = (i % columns) * (side + GAP) + "px";
			tile.style.top = Math.floor(i / columns) * (side + GAP) + "px";
			tile.style.width = tile.style.height = side + "px";
		}

		function createPhoto() {
			const tile = create("div", "photogrid-photo");
			tile.setAttribute("role", "option");
			tile.ariaSelected = "false";
			tile.ariaLabel = texts.loading;
			tile.ariaBusy = "true";
			return tile;
		}

		const nameOf = (photo) => photo.file.path.slice(photo.file.path.lastIndexOf("/") + 1);
		function labelOf({ file, day }) {
			// The day on a clock where it was taken, so no time zone matters.
			const taken = (day ?? file.meta?.taken_at ?? file.modified_at)?.slice(0, 10);
			const parts = [nameOf({ file })];
			if (taken) parts.push(dayName.format(new Date(taken + "T00:00:00Z")));
			if (file.meta?.duration_seconds) parts.push(texts.video + " " + length(file.meta.duration_seconds));
			if (file.nas_status === "deleted") parts.push(texts.gone);
			return parts.join(", ");
		}

		function drawPhoto(tile, photo, key) {
			if (photo) tile.ariaSelected = String(isChosen(photo.file.id, key));
			if (!photo || tile.photo === photo) return;
			tile.photo = photo;
			tile.ariaBusy = null;
			tile.ariaLabel = tile.title = labelOf(photo);
			const name = () => create("span", "photogrid-name", nameOf(photo));
			const parts = [];
			if ((photo.preview?.url || photo.preview?.load) && (photo.preview.available ?? "local") === "local") {
				const picture = create("img");
				picture.alt = "";
				picture.decoding = "async";
				picture.draggable = false;
				picture.addEventListener("error", () => picture.replaceWith(name()));
				if (photo.preview.load) {
					const wanted = () => tile.isConnected && tile.photo === photo;
					photo.preview.load(wanted).then((url) => (picture.src = url), () => picture.replaceWith(data.names ? "" : name()));
				} else {
					picture.src = photo.preview.url;
				}
				parts.push(picture);
				if (data.names) parts.push(name());
			} else {
				parts.push(name());
			}
			if (photo.file.meta?.duration_seconds) parts.push(create("span", "photogrid-length", "▶ " + length(photo.file.meta.duration_seconds)));
			tile.replaceChildren(...parts);
		}

		// What is loaded.

		// loadMonths returns whether there is a new list.
		async function loadMonths() {
			stop.abort();
			const mine = (stop = new AbortController());
			requests = 0;
			for (const state of loaded.values()) {
				state.stop?.abort();
				state.busy = false;
			}
			counting = true;
			root.ariaBusy = "true";
			if (!buckets.length) tell(texts.loading);
			try {
				const answer = await loader.months({ tape: view.tape, q: view.q, signal: mine.signal });
				if (mine.signal.aborted) return false;
				buckets = answer.filter((b) => b.files > 0);
			} catch (e) {
				if (mine.signal.aborted) return false;
				counting = false;
				root.ariaBusy = null;
				buckets = [];
				loaded = new Map();
				build();
				show();
				tell(texts.failed, true);
				return false;
			}
			tell(buckets.length ? "" : texts.nothing);
			counting = false;
			root.ariaBusy = null;
			return true;
		}

		function tell(text, again) {
			message.replaceChildren(...(text ? [create("p", "", text)] : []));
			says.textContent = text;
			if (!again) return;
			const button = create("button", "btn", texts.again);
			button.type = "button";
			button.addEventListener("click", reload);
			message.append(button);
		}

		// load asks for what the window needs now and nobody has asked for. Months that went by
		// while requests were running are left out.
		function load(wanted) {
			if (counting) return;
			const inWindow = -topOfCanvas();
			const distance = (s) => Math.max(0, s.top - inWindow - innerHeight, inWindow - s.top - s.height);
			for (const s of [...wanted].sort((a, b) => distance(a) - distance(b))) {
				if (requests >= REQUESTS) return;
				if (s.folded) continue;
				let state = loaded.get(s.key);
				if (!state) loaded.set(s.key, (state = { items: [], next: undefined, busy: false, failed: false, stale: false, counted: signature(s.buckets[0]) }));
				const needed = Math.min(s.shown, Math.ceil((inWindow + innerHeight * 1.5 - s.top - s.begin) / (side + GAP) + 1) * columns);
				if (state.busy || state.failed) continue;
				if (state.stale) renew(s, state);
				else if (state.next !== null && state.items.length < needed) loadPhotos(s, state);
			}
		}

		async function loadPhotos(s, state) {
			await work(state, async (signal) => {
				const answer = await ask(s, signal, state.next, opened.has(s.key) ? PAGE : FIRST_PAGE);
				if (signal.aborted) return;
				state.items.push(...answer.items);
				state.next = answer.next_cursor || null;
			});
			fit(s, state);
			drawSoon();
		}

		const ask = ({ buckets: [{ month, tape }] }, signal, cursor, limit) => loader.photos({ month, tape: tape || "none", q: view.q, cursor, signal, limit });

		// renew loads what there is of a month again. The old photos stay until then, so nothing
		// flickers, and what somebody looks at keeps its place.
		async function renew(s, state) {
			const items = [], counted = signature(s.buckets[0]);
			let next, done = false;
			await work(state, async (signal) => {
				do {
					const answer = await ask(s, signal, next, Math.min(PAGE, Math.max(FIRST_PAGE, state.items.length - items.length)));
					if (signal.aborted) return;
					items.push(...answer.items);
					next = answer.next_cursor || null;
				} while (next && items.length < state.items.length);
				done = true;
			});
			if (!done) return drawSoon();
			const before = new Map(state.items.map((one) => [one.file.id, one]));
			again(() => {
				state.items = items.map((one) => {
					const old = before.get(one.file.id);
					return old && JSON.stringify(old) === JSON.stringify(one) ? old : one;
				});
				const now = bucketOf(s.key);
				Object.assign(state, { next, counted, stale: !now || counted !== signature(now) });
				keepChosen(s.buckets[0], items);
			});
			fit(s, state);
		}

		// work runs requests for a month, until somebody has scrolled by. If its photos have
		// changed since the first page, it is loaded from the beginning.
		async function work(state, requestsOf) {
			const all = stop.signal, mine = (state.stop = new AbortController()).signal;
			state.busy = true;
			requests++;
			try {
				await requestsOf(mine);
			} catch (e) {
				if (all.aborted) return;
				if (mine.aborted) {
					// Nobody needs it now.
				} else if (e.status === 409) {
					state.stale = true;
					refresh();
				} else {
					state.failed = !state.stale; // better old photos than none
					state.stale = false;
				}
			}
			if (all.aborted) return;
			state.busy = false;
			requests--;
		}

		// fit corrects the number of photos, if the catalog has changed since they were counted.
		function fit(s, state) {
			const bucket = bucketOf(s.key);
			if (!bucket || state.next !== null || state.stale || bucket.files === state.items.length || loaded.get(s.key) !== state) return;
			bucket.files = state.items.length;
			state.counted = signature(bucket);
			again(() => (buckets = buckets.filter((b) => b.files > 0)));
			recount();
		}

		// again computes everything anew. The photo with the focus stays where it is in the window,
		// or else what is at the top of the window.
		function again(change) {
			const y = -topOfCanvas();
			const s = y > 0 && sections.length ? sections[sectionAt(y + SPACE)] : null;
			const row = s && y > s.top + s.begin ? Math.floor((y - s.top - s.begin) / (side + GAP)) : -1;
			const month = s?.buckets[0].month, index = row * columns, before = side + GAP;
			const rest = s ? y - s.top - (row < 0 ? 0 : s.begin + row * before) : 0;
			const top = row < 0 ? undefined : loaded.get(s.key)?.items[index]?.file.id;
			const focused = canvas.contains(document.activeElement) ? document.activeElement.photo?.file.id : undefined;
			const focusedKey = cursor?.key;
			const focusedTop = focused === undefined ? -1 : document.activeElement.getBoundingClientRect().top;
			change?.();
			build();
			place();
			const holder = focused === undefined ? undefined : sectionOf(focusedKey);
			const at = indexOf(focusedKey, focused);
			const there = at >= 0 && at < (holder?.shown ?? 0);
			const now = s && (sectionOf(s.key) ?? sections[indexOfMonth(month)]);
			let to;
			if (there && y > 0 && focusedTop >= 0 && focusedTop < innerHeight) {
				to = holder.top + holder.begin + Math.floor(at / columns) * (side + GAP) - focusedTop;
			} else if (now) {
				const found = now.key === s.key ? indexOf(s.key, top) : -1;
				const same = row >= 0 && now.key === s.key ? Math.min(Math.floor((found < 0 ? index : found) / columns), now.rows - 1) : -1;
				to = now.top + (same < 0 ? Math.min(rest, now.height) : now.begin + (same + rest / before) * (side + GAP));
			}
			if (to !== undefined && Math.abs(to + topOfCanvas()) >= 1) scrollTo(to); // it would stop a finger that scrolls
			if (there && at !== cursor.index) {
				cursor = { key: focusedKey, index: at };
				draw();
				tileAt(focusedKey, at)?.focus({ preventScroll: true });
			}
			draw();
		}
		// indexOf returns where a photo is in its month, or -1.
		const indexOf = (key, id) => (id === undefined ? -1 : (loaded.get(key)?.items.findIndex((one) => one.file.id === id) ?? -1));
		function tileAt(key, index) {
			const month = [...canvas.children].find((one) => one.photogridName === key);
			return [...(month?.parts.pictures.children ?? [])].find((one) => one.photogridIndex === index);
		}
		function show() {
			place();
			draw();
		}

		let frame = 0;
		function drawSoon() {
			frame ||= requestAnimationFrame(() => {
				frame = 0;
				draw();
			});
		}

		// scrollTo brings a height of the canvas to the top of the window.
		const height = () => scrollY + root.getBoundingClientRect().top;
		let above = height(); // what is above the grid
		function scrollTo(y) {
			above = height(); // a change of it is in y already
			window.scrollTo(0, Math.max(0, scrollY + topOfCanvas() + y));
		}

		// What somebody does.

		function toggleMonth(s) {
			if (s.folded) {
				again(() => s.buckets.forEach((b) => unfolded.add(keyOf(b.month, b.tape))));
				focusOn(s.key, 0);
				return;
			}
			again(() => opened.delete(s.key) || opened.add(s.key));
			// After "Show fewer", the button may be far above.
			if (sectionOf(s.key).top < -topOfCanvas()) scrollTo(sectionOf(s.key).top);
		}

		// choose selects a photo, or takes it out again.
		function choose(tile) {
			const photo = tile.photo;
			if (!photo) return;
			const s = tile.closest(".photogrid-month").photogrid;
			setChosen(photo, s, !isChosen(photo.file.id, s.key));
			cursor = { key: s.key, index: tile.photogridIndex };
			draw();
			drawSelection();
		}

		const isChosen = (id, key) => chosen.has(id) || (whole.has(key) && !whole.get(key).except.has(id));

		function setChosen({ file }, { key, tape }, on) {
			const month = whole.get(key), size = file.size_bytes ?? 0;
			if (!month) {
				if (on) chosen.set(file.id, { key, tape, path: file.path, size });
				else chosen.delete(file.id);
			} else if (on) {
				month.except.delete(file.id);
			} else if (month.except.set(file.id, size).size >= month.files) {
				whole.delete(key);
			}
		}

		// setWhole selects a month with all that is in it, or nothing of it.
		function setWhole({ month, tape, files, size_bytes: size = 0 }, on) {
			const key = keyOf(month, tape);
			for (const [id, one] of chosen) if (one.key === key) chosen.delete(id);
			if (on) whole.set(key, { month, tape, files, size, except: new Map() });
			else whole.delete(key);
		}

		// countChosen counts what is selected of some months. With a text in the filter, only what
		// is loaded tells which of the photos of a whole month are shown.
		function countChosen(some) {
			let n = 0;
			const loose = new Map();
			for (const one of chosen.values()) loose.set(one.key, (loose.get(one.key) ?? 0) + 1);
			for (const { month, tape, files } of some) {
				const key = keyOf(month, tape), all = whole.get(key);
				if (!all) n += loose.get(key) ?? 0;
				else if (!view.q) n += files - all.except.size;
				else n += files - (loaded.get(key)?.items.filter((one) => all.except.has(one.file.id)).length ?? 0);
			}
			return n;
		}

		// chooseAll selects all photos of a month, or none if all are selected.
		async function chooseAll(s) {
			const on = countChosen(s.buckets) < s.files;
			if (view.q) await chooseFound(s, on);
			else for (const bucket of s.buckets) setWhole(bucket, on);
			draw();
			drawSelection();
		}

		// chooseFound does it with the photos that the text in the filter has left. They are no
		// whole month, so it has to load them.
		async function chooseFound(s, on) {
			const signal = stop.signal, found = [];
			root.ariaBusy = "true";
			try {
				for (let next; next !== null; ) {
					const answer = await ask(s, signal, next, PAGE);
					if (signal.aborted) return;
					found.push(...answer.items);
					next = answer.next_cursor || null;
				}
			} catch {
				if (!signal.aborted) tell(texts.failed, true);
				return;
			} finally {
				if (!signal.aborted) root.ariaBusy = null;
			}
			for (const photo of found) setChosen(photo, s, on);
		}

		// recount brings the whole months up to date with the buckets. If a tape was lost, its
		// photos are on the copy now, in another bucket with as many.
		function recount() {
			if (view.q) return drawWhole();
			if (view.tape) monthsOn.delete(view.tape);
			else monthsOn.clear();
			const now = new Map();
			for (const bucket of buckets.toReversed()) {
				now.set(keyOf(bucket.month, bucket.tape), bucket);
				if (!bucket.tape) continue;
				if (!monthsOn.has(bucket.tape)) monthsOn.set(bucket.tape, []);
				monthsOn.get(bucket.tape).push(bucket.month);
			}
			for (const [key, one] of [...whole]) {
				if (view.tape && one.tape !== view.tape) continue; // nothing is known about it
				let bucket = now.get(key);
				if (!bucket) {
					whole.delete(key);
					bucket = view.tape ? undefined : buckets.find((b) => b.tape && b.month === one.month && b.files === one.files && !whole.has(keyOf(b.month, b.tape)));
					if (!bucket) continue;
				}
				if (one.except.size >= bucket.files) {
					whole.delete(key);
					continue;
				}
				whole.set(keyOf(bucket.month, bucket.tape), { ...one, tape: bucket.tape, files: bucket.files, size: bucket.size_bytes ?? 0 });
			}
			for (const [id, one] of chosen) if (whole.has(one.key) && !whole.get(one.key).except.has(id)) chosen.delete(id);
			drawSelection();
			draw();
		}

		// ranges returns the whole months, with those that follow each other on a tape as one.
		function ranges() {
			const all = [];
			for (const one of [...whole.values()].sort((a, b) => (a.tape + a.month < b.tape + b.month ? -1 : 1))) {
				const last = all.at(-1), months = monthsOn.get(one.tape);
				const next = last && (months ? months[months.indexOf(last.last) + 1] : monthAfter(last.last));
				if (last?.tape === one.tape && next === one.month) {
					last.last = one.month;
					last.except.push(...one.except.keys());
				} else {
					all.push({ tape: one.tape, first: one.month, last: one.month, except: [...one.except.keys()] });
				}
			}
			return all;
		}

		canvas.addEventListener("click", (e) => {
			const tile = e.target.closest(".photogrid-photo");
			if (!tile) return;
			tile.focus({ preventScroll: true });
			choose(tile);
		});
		canvas.addEventListener("focusin", (e) => {
			const tile = e.target.closest(".photogrid-photo");
			if (tile) cursor = { key: tile.closest(".photogrid-month").photogrid.key, index: tile.photogridIndex };
		});
		// When the focus has gone, the photo that had it may go too.
		canvas.addEventListener("focusout", () => drawSoon());

		canvas.addEventListener("keydown", (e) => {
			const tile = e.target.closest(".photogrid-photo");
			if (!tile || e.altKey || e.metaKey) return;
			const s = tile.closest(".photogrid-month").photogrid;
			const i = tile.photogridIndex, last = s.shown - 1;
			const all = sections.filter((one) => !one.folded);
			const at = all.indexOf(s);
			const above = all[at - 1], below = all[at + 1];
			const to = {
				ArrowRight: () => (i < last ? [s, i + 1] : below && [below, 0]),
				ArrowLeft: () => (i > 0 ? [s, i - 1] : above && [above, above.shown - 1]),
				ArrowDown: () => (i + columns <= last ? [s, i + columns] : Math.floor(i / columns) < s.rows - 1 ? [s, last] : below && [below, Math.min(i % columns, below.shown - 1)]),
				ArrowUp: () => (i >= columns ? [s, i - columns] : above && [above, Math.min((above.rows - 1) * columns + (i % columns), above.shown - 1)]),
				Home: () => (e.ctrlKey ? [all[0], 0] : [s, 0]),
				End: () => (e.ctrlKey ? [all.at(-1), all.at(-1).shown - 1] : [s, last]),
				PageDown: () => below && [below, 0],
				PageUp: () => (i > 0 ? [s, 0] : above && [above, 0]),
			}[e.key];
			if (to) {
				const next = to();
				if (next) focusOn(next[0].key, next[1]);
			} else if (e.key === " " || e.key === "Enter") {
				if (!e.repeat) choose(tile);
			} else {
				return;
			}
			e.preventDefault();
		});

		// focusOn moves the focus to a photo, also to one that is not in the document yet.
		function focusOn(key, index) {
			const s = sectionOf(key);
			if (!s) return;
			cursor = { key, index };
			const y = s.top + (index < columns ? 0 : s.begin + Math.floor(index / columns) * (side + GAP));
			const end = s.top + s.begin + (Math.floor(index / columns) + 1) * (side + GAP);
			const top = -topOfCanvas();
			// The selection may cover the lower edge of a small window.
			const covered = panel && getComputedStyle(panel).position === "fixed" ? panel.offsetHeight + 12 : 0;
			if (y < top) scrollTo(y);
			else if (end > top + innerHeight - covered) scrollTo(end - innerHeight + covered);
			draw();
			tileAt(key, index)?.focus({ preventScroll: true });
		}

		// tabStop is the one photo that the key Tab reaches: the last one that had the focus, or
		// the first one in the window if that is far away.
		function tabStop(wanted, inWindow) {
			const s = cursor && wanted.find((one) => one.key === cursor.key && !one.folded);
			if (s && cursor.index < s.shown) {
				const y = s.top + s.begin + Math.floor(cursor.index / columns) * (side + GAP);
				const focused = document.activeElement;
				if ((y + side > inWindow && y < inWindow + innerHeight) || (focused?.photogridIndex === cursor.index && canvas.contains(focused))) return cursor;
			}
			for (const one of wanted) {
				if (one.folded || one.top + one.height <= inWindow) continue;
				const row = Math.max(0, Math.ceil((inWindow - one.top - one.begin) / (side + GAP)));
				if (row < one.rows) return { key: one.key, index: row * columns };
			}
			return null;
		}

		// The selection.

		function drawSelection() {
			root.dispatchEvent(new CustomEvent("photogrid:selected", { detail: [...chosen.keys()] }));
			if (!panel) return;
			keep();
			const part = (name) => panel.querySelector(`[data-photogrid-${name}]`);
			const months = [...whole.values()].map((one) => ({
				tape: one.tape, files: one.files - one.except.size, size: one.size - [...one.except.values()].reduce((sum, size) => sum + size, 0),
			}));
			const selected = [...months, ...[...chosen.values()].map(({ tape, size }) => ({ tape, size, files: 1 }))];
			const onTape = selected.filter((one) => one.tape);
			const filesOf = (some) => some.reduce((sum, one) => sum + one.files, 0);
			const n = filesOf(selected), restorable = filesOf(onTape);
			const bytes = size(selected.reduce((sum, one) => sum + one.size, 0));
			panel.classList.toggle("photos-selection--some", n > 0);
			set(part("count"), n ? fill(texts.selected, { n: count.format(n) }) : texts.none_selected);
			if (part("bytes")) set(part("bytes"), n ? bytes : "");
			const needed = [...new Set(onTape.map((one) => one.tape))].sort();

			const facts = part("facts");
			if (facts) {
				const rows = [];
				const row = (label, ...values) => rows.push(create("dt", "", label), ...values);
				if (needed.length) {
					row(texts.tape_label, ...needed.map((id) => {
						const fact = create("dd");
						fact.append(create("code", "", id));
						const rest = [tapes.get(id)?.name, tapes.get(id)?.place && fill(texts.at, { place: tapes.get(id).place })];
						if (needed.length > 1) rest.push(filesText(filesOf(onTape.filter((one) => one.tape === id))));
						fact.append(rest.filter(Boolean).map((text) => " · " + text).join(""));
						return fact;
					}));
				}
				if (whole.size) {
					const name = (month) => titleOf({ buckets: [{ month }] });
					const all = ranges().map(({ first, last }) => (first === last ? name(first) : fill(texts.to, { first: name(first), last: name(last) })));
					row(texts.months_label, create("dd", "", all.length > 3 ? fill(texts.months, { n: count.format(whole.size) }) : all.join(", ")));
				}
				if (chosen.size) {
					const folders = [...new Set([...chosen.values()].map((one) => one.path.slice(0, one.path.lastIndexOf("/") + 1)))];
					const short = (path) => (data.root && path.startsWith(data.root) ? path.slice(data.root.length) : path) || "/";
					row(texts.folder_label, create("dd", "", folders.length > 3 ? fill(texts.folders, { n: count.format(folders.length) }) : folders.map(short).sort().join(", ")));
				}
				facts.replaceChildren(...rows);
				facts.hidden = rows.length === 0;
			}
			const rest = part("rest");
			if (rest) {
				const none = n - restorable;
				set(rest, none === 1 ? texts.nas_note_one : none ? fill(texts.nas_note, { n: count.format(none) }) : "");
				rest.hidden = none === 0;
			}
			const restore = part("restore");
			if (restore) {
				restore.hidden = restorable === 0;
				const button = restore.querySelector("button");
				if (restorable) set(button, restorable === 1 ? texts.restore_one : fill(texts.restore, { n: count.format(restorable) }));
			}
			for (const element of panel.querySelectorAll("[data-photogrid-some]")) element.hidden = n === 0;
			for (const element of panel.querySelectorAll("[data-photogrid-none]")) element.hidden = n > 0;
			set(part("status"), n ? fill(texts.announce, { n: count.format(n), size: bytes, tapes: needed.join(", ") || texts.on_no_tape }) : texts.none_selected);
			drawWhole();
		}

		// The list of years and its button.

		const wholeList = wholes?.querySelector("select"), wholeButton = wholes?.querySelector("button");
		const bucketsOfYear = () => buckets.filter((b) => b.tape && b.month && b.month.startsWith(wholeList.value));
		function drawWhole() {
			if (!wholes) return;
			const years = [...new Set(buckets.filter((b) => b.tape && b.month).map((b) => b.month.slice(0, 4)))];
			wholes.hidden = years.length === 0 || view.q !== ""; // a text leaves no whole months
			if (wholes.hidden) return;
			if ([...wholeList.options].map((one) => one.value).join() !== ["", ...years].join()) { // the list may be open
				const before = wholeList.value;
				wholeList.replaceChildren(new Option(texts.everything, ""), ...years.map((year) => new Option(year, year)));
				wholeList.value = years.includes(before) ? before : "";
			}
			const some = bucketsOfYear(), files = some.reduce((sum, b) => sum + b.files, 0);
			set(wholeButton, fill(countChosen(some) < files ? texts.select_files : texts.unselect_files, { files: filesText(files) }));
		}
		wholeList?.addEventListener("change", drawWhole);
		wholeButton?.addEventListener("click", () => {
			const some = bucketsOfYear();
			const on = countChosen(some) < some.reduce((sum, b) => sum + b.files, 0);
			for (const bucket of some) setWhole(bucket, on);
			draw();
			drawSelection();
		});

		// The selection outlives the page, so that it is there after the way to the restore and back.

		const storeAs = "photogrid:" + root.dataset.months;
		function keep() {
			if (!restoreForm) return;
			try {
				if (!chosen.size && !whole.size) sessionStorage.removeItem(storeAs);
				else sessionStorage.setItem(storeAs, JSON.stringify({ chosen: [...chosen], whole: [...whole].map(([key, one]) => [key, { ...one, except: [...one.except] }]) }));
			} catch { /* there may be no room, or no right */ }
		}
		function recall() {
			if (!restoreForm) return;
			try {
				const kept = JSON.parse(sessionStorage.getItem(storeAs)) ?? { chosen: [], whole: [] };
				for (const [id, one] of kept.chosen) chosen.set(id, one);
				for (const [key, one] of kept.whole) whole.set(key, { ...one, except: new Map(one.except) });
			} catch { /* then nothing is selected */ }
		}

		panel?.addEventListener("click", (e) => {
			if (!e.target.closest("[data-photogrid-clear]")) return;
			chosen.clear();
			whole.clear();
			drawSelection();
			draw();
			// The button has gone, and the focus with it.
			if (cursor && sectionOf(cursor.key)) focusOn(cursor.key, cursor.index);
		});
		// The form has no field for each file, because there can be thousands.
		restoreForm?.addEventListener("formdata", (e) => {
			const collection = e.formData.get("collection");
			for (const { tape, first, last, except } of ranges()) {
				e.formData.append("photos", [collection, first + ".." + last, tape, ...(except.length ? [pick(except)] : [])].join(":"));
			}
			const ids = [...chosen].filter(([, one]) => one.tape).map(([id]) => id);
			if (ids.length > ONE_BY_ONE) e.formData.append("picked", pick(ids));
			else for (const id of ids) e.formData.append("file", id);
		});

		// The filter, and the address of the page.

		function indexOfMonth(month) {
			const i = sections.findIndex((s) => s.buckets.at(-1).month <= month);
			return i < 0 ? sections.length - 1 : i;
		}
		// goTo shows a month, or the first one before it.
		function goTo(month) {
			if (sections.length) scrollTo(sections[indexOfMonth(month)].top - ABOVE);
			draw();
		}

		// years fills the list "Jump to": the years, and a line for the folded months.
		function years() {
			if (!fields.at) return;
			const options = new Map();
			for (const s of sections) {
				const label = s.folded ? titleOf(s) : s.buckets[0].month.slice(0, 4) || texts.undated;
				if (!options.has(label)) options.set(label, new Option(label, s.buckets[0].month));
			}
			const there = [...fields.at.options].map((one) => one.label + one.value).join();
			if (there === [...options.values()].map((one) => one.label + one.value).join()) return; // the list may be open
			fields.at.replaceChildren(...options.values());
			fields.at.disabled = options.size === 0;
		}

		let later = 0;
		// follow says in the list and in the address which month is at the top of the window.
		function follow(inWindow) {
			const s = sections[sectionAt(inWindow + ABOVE + 1)];
			if (!s) return;
			if (fields.at && document.activeElement !== fields.at) {
				const label = s.folded ? titleOf(s) : s.buckets[0].month.slice(0, 4) || texts.undated;
				for (const option of fields.at.options) if (option.label === label) fields.at.value = option.value;
			}
			clearTimeout(later);
			later = setTimeout(() => remember(inWindow + ABOVE > 0 ? s.buckets[0].month : ""), 200);
		}

		function remember(month) {
			const address = new URL(location.href);
			const state = { at: month, tape: view.tape, q: view.q, size: view.size === "medium" ? "" : view.size };
			for (const [name, value] of Object.entries(state)) {
				if (value) address.searchParams.set(name, value);
				else address.searchParams.delete(name);
			}
			if (address.href === location.href) return;
			try {
				history.replaceState(history.state, "", address);
			} catch { /* a browser may not allow it for a file */ }
		}

		async function reload() {
			if (!(await loadMonths())) return;
			loaded = new Map();
			for (const child of [...canvas.children]) remove(child);
			build();
			show();
			years();
			recount();
			follow(-topOfCanvas());
			// A job may have written what was selected before the page was loaded.
			const there = new Set(buckets.map((b) => keyOf(b.month, b.tape)));
			const gone = new Set([...chosen.values()].map((one) => one.key).filter((key) => !there.has(key)));
			if (!view.tape && !view.q && gone.size) findChosen(gone, stop.signal);
		}

		// Everything that says that the photos of a month or their order have changed.
		const signature = (b) => [b.files, b.size_bytes, b.previews, b.previews_tape, b.version].join();

		let planned = 0, refreshed = -REFRESH, asked = 0, refreshing = false;
		// refresh looks for changes soon.
		function refresh() {
			if (planned) return;
			asked = performance.now();
			plan();
		}
		function plan() {
			const now = performance.now();
			const at = Math.max(now, refreshed + REFRESH, Math.min(moved + STILL, asked + LATEST));
			planned = setTimeout(async () => {
				if (refreshing || counting || (performance.now() < moved + STILL && performance.now() < asked + LATEST)) return plan();
				planned = 0;
				refreshed = performance.now();
				refreshing = true;
				await look().finally(() => (refreshing = false));
			}, at - now);
		}

		// look counts the photos again, and loads the months again that have changed. If that
		// does not work, the old list is better than none.
		async function look() {
			const signal = stop.signal;
			let answer;
			try {
				answer = await loader.months({ tape: view.tape, q: view.q, signal });
			} catch {
				return;
			}
			if (signal.aborted) return;
			const before = new Map(buckets.map((b) => [keyOf(b.month, b.tape), signature(b)]));
			const now = new Map(answer.filter((b) => b.files > 0).map((b) => [keyOf(b.month, b.tape), b]));
			for (const [key, state] of loaded) {
				const b = now.get(key);
				if (!b) loaded.delete(key);
				// A preview that was missing can be there now, also one that a job loads from a tape.
				else if (state.failed || state.counted !== signature(b) || state.items.some(({ preview: p }) => p?.available === "none" || (p?.available === "on_tape" && b.previews === "local"))) state.stale = true;
				state.failed = false;
			}
			const changed = new Set([...before.keys()].filter((key) => !now.has(key) || signature(now.get(key)) !== before.get(key)));
			if (changed.size || now.size !== before.size) {
				again(() => (buckets = [...now.values()]));
				tell(buckets.length ? "" : texts.nothing);
				years();
				recount();
				follow(-topOfCanvas());
				findChosen(changed, signal);
			} else {
				draw();
			}
		}

		// keepChosen brings the selection up to date with photos of a bucket.
		function keepChosen({ month, tape }, items) {
			let changed = false;
			for (const { file } of items) {
				const one = chosen.get(file.id);
				if (!one || (one.key === keyOf(month, tape) && one.path === file.path && one.size === (file.size_bytes ?? 0))) continue;
				chosen.set(file.id, { key: keyOf(month, tape), tape, path: file.path, size: file.size_bytes ?? 0 });
				changed = true;
			}
			if (changed) drawSelection();
		}

		// findChosen looks for the selected photos of some buckets in all buckets of the same
		// months, because a job has perhaps written them to a tape.
		async function findChosen(keys, signal) {
			const missing = new Set([...chosen].filter(([, one]) => keys.has(one.key)).map(([id]) => id));
			const months = new Set([...missing].map((id) => chosen.get(id).key.split("/")[0]));
			try {
				for (const bucket of buckets.filter((b) => months.has(b.month))) {
					for (let cursor; missing.size && cursor !== null; ) {
						const answer = await ask({ buckets: [bucket] }, signal, cursor, PAGE);
						if (signal.aborted) return;
						keepChosen(bucket, answer.items);
						for (const { file } of answer.items) missing.delete(file.id);
						cursor = answer.next_cursor || null;
					}
				}
			} catch { /* the next change tries it again */ }
			drawSoon();
		}

		let typing = 0;
		function changeView() {
			clearTimeout(typing);
			const before = view;
			view = viewOfForm();
			if (before.tape !== view.tape || before.q !== view.q) {
				const top = topOfCanvas();
				if (top < 0) window.scrollTo(0, scrollY + root.getBoundingClientRect().top - 12);
				reload();
			} else if (before.size !== view.size) {
				again();
			}
		}
		form?.addEventListener("input", (e) => {
			if (e.target !== fields.q) return;
			clearTimeout(typing);
			typing = setTimeout(changeView, 250);
		});
		form?.addEventListener("change", (e) => {
			if (e.target === fields.at) goTo(fields.at.value);
			else changeView();
		});
		form?.addEventListener("submit", (e) => {
			e.preventDefault();
			changeView();
		});

		const stir = () => (moved = performance.now());
		addEventListener("scroll", () => {
			stir();
			drawSoon();
		}, { passive: true });
		for (const what of ["pointerdown", "pointermove", "keydown"]) root.addEventListener(what, stir, { passive: true });
		addEventListener("resize", drawSoon);
		new ResizeObserver(() => {
			if (canvas.clientWidth !== width && canvas.clientWidth > 0) again();
		}).observe(canvas);

		// Something above the grid comes or goes, such as how far the previews are. That does not
		// move what somebody looks at.
		new ResizeObserver(() => {
			const before = above;
			above = height();
			if (Math.abs(above - before) >= 1 && (before < scrollY || root.contains(document.activeElement))) window.scrollBy(0, above - before);
		}).observe(document.body);

		root.addEventListener("photogrid:refresh", refresh);

		recall();
		drawSelection();
		reload().then(() => {
			const at = new URL(location.href).searchParams.get("at");
			if (at) goTo(at);
			root.classList.add("photogrid--ready");
		});
		return { refresh };
	}

	photogrid.size = size;
	photogrid.pick = pick;
	photogrid.plain = plain;
	window.photogrid = photogrid;

	// The script is at the end of the page, or has the attribute defer.
	for (const root of document.querySelectorAll("[data-photogrid]")) {
		// The address of the page says which month it shows. A browser would scroll to the same
		// number of pixels, before the months are there.
		history.scrollRestoration = "manual";
		photogrid(root);
	}
})();
