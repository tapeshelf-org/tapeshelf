// The page with the photos on a tape, which is opened without tapeshelf and perhaps in many
// years. photogrid.js draws the grid; this finds the photos and their pictures. Both are in
// one file on the tape.
//
// A page from file:// cannot read the files next to it, but it can add a script. So the
// photos are in scripts with names, and the pictures in others, and each calls one of these
// two functions. A script is loaded when somebody comes near its photos, because a tape can
// have hundreds of thousands. "The page" in docs/tape-format.md describes the files.
"use strict";
(() => {
	const PATH = 0, SIZE = 1, TAKEN = 2, SECONDS = 3, PICTURES = 4, PLACE = 5, MISSING = 6, KIND = 7, FILE = 8, INSIDE = 9; // of a row

	const KEPT = 8; // scripts with pictures that stay in memory; each has a few megabytes
	const AT_ONCE = 2; // a tape can only be in one place
	const LISTED = 50; // selected photos whose place is shown

	const root = document.getElementById("photos");
	const data = JSON.parse(root.querySelector("script").textContent);
	const fill = (text, values) => text.replace(/\{(\w+)\}/g, (_, name) => values[name] ?? "");

	// What the scripts have given, by their numbers.
	const arrived = { photos: new Map(), pictures: new Map() };
	window.tapeshelf = {
		photos: (number, rows) => arrived.photos.set(number, rows),
		pictures: (number, pictures) => arrived.pictures.set(number, pictures),
	};

	function run(kind, number) {
		return new Promise((done, failed) => {
			const script = document.createElement("script");
			const name = kind === "photos" ? "list" : "pictures";
			script.src = data.folder + name + "-" + String(number).padStart(4, "0") + ".js";
			const end = () => {
				script.remove();
				const content = arrived[kind].get(number);
				arrived[kind].delete(number);
				if (content) done(content);
				else failed(new Error(script.src + " could not be read"));
			};
			script.addEventListener("load", end);
			script.addEventListener("error", end);
			document.head.append(script);
		});
	}

	// The photos. All of them have a number, from the newest one on.

	// The months are [month, files, missing], and the lists [number, first photo].
	const months = data.months.map(([month, files, missing], i, all) => ({ month, files, missing, first: all.slice(0, i).reduce((sum, one) => sum + one[1], 0) }));
	const total = data.months.reduce((sum, one) => sum + one[1], 0);
	const lists = data.lists.map(([number, first], i, all) => ({ number, first, end: all[i + 1]?.[1] ?? total, rows: null, texts: null }));

	function rowsOf(list) {
		list.rows ??= run("photos", list.number).catch((e) => {
			list.rows = null;
			throw e;
		});
		return list.rows;
	}
	async function row(n) {
		const list = lists.findLast((one) => one.first <= n);
		return (await rowsOf(list))[n - list.first];
	}

	// The photos that the filter leaves, by their month, or null for all.
	let found = null;

	// find looks at each photo, as the search of tapeshelf does: each word is somewhere in the
	// path, and accents and capital letters do not count.
	async function find(q, missing, signal) {
		const words = photogrid.plain(q).split(/\s+/).filter(Boolean);
		const numbers = new Map(months.map((one) => [one.month, []]));
		for (const list of lists) {
			const within = months.filter((one) => one.first < list.end && one.first + one.files > list.first);
			if (missing && !within.some((one) => one.missing)) continue;
			const rows = await rowsOf(list);
			if (signal.aborted) return null;
			if (words.length) list.texts ??= rows.map((one) => photogrid.plain(one[PATH]));
			for (const one of within) {
				const end = Math.min(one.first + one.files, list.end);
				for (let n = Math.max(one.first, list.first); n < end; n++) {
					const i = n - list.first;
					if ((!missing || !rows[i][PICTURES]) && words.every((word) => list.texts[i].includes(word))) numbers.get(one.month).push(n);
				}
			}
		}
		return numbers;
	}

	const loader = {
		months: async ({ tape, q, signal }) => {
			const missing = tape === "missing";
			const numbers = q || missing ? await find(q, missing, signal) : null;
			if (!signal.aborted) found = numbers;
			return months.map((one) => ({
				month: one.month, tape: data.tape, files: numbers ? numbers.get(one.month).length : one.files,
				previews: missing || one.missing === one.files ? "none" : "local",
			}));
		},
		photos: async ({ month, cursor, limit }) => {
			const { first, files } = months.find((one) => one.month === month);
			const from = Number(cursor || 0), numbers = found?.get(month);
			const all = numbers ? numbers.length : files, to = Math.min(from + limit, all);
			const items = [];
			for (let i = from; i < to; i++) items.push(itemOf(numbers ? numbers[i] : first + i, await row(numbers ? numbers[i] : first + i)));
			return { items, next_cursor: to < all ? String(to) : null };
		},
	};

	const itemOf = (n, one) => ({
		day: one[TAKEN].slice(0, 10),
		file: { id: n, path: one[PATH], size_bytes: one[SIZE], meta: { duration_seconds: one[SECONDS] } },
		preview: one[PICTURES] ? { load: (wanted) => picture(one[PICTURES], one[PLACE], wanted) } : null,
	});

	// The pictures. What is asked for last comes first, because somebody looks at it now.

	const kept = new Map(); // the scripts by their numbers, the one that was used last at the end
	const waiting = new Map(); // what is asked for of each script: {place, wanted, done, failed}
	const running = new Set();

	function picture(number, place, wanted) {
		return new Promise((done, failed) => {
			const there = kept.get(number);
			if (there) {
				kept.delete(number);
				kept.set(number, there);
				return done(address(there, place));
			}
			const asked = waiting.get(number) ?? [];
			waiting.delete(number);
			waiting.set(number, [...asked, { place, wanted, done, failed }]);
			queueMicrotask(next);
		});
	}
	const address = (pictures, place) => "data:image/jpeg;base64," + (pictures[place] ?? "");

	function next() {
		for (const [number, asked] of [...waiting].reverse()) {
			if (running.size >= AT_ONCE) return;
			if (running.has(number)) continue;
			if (!asked.some((one) => one.wanted())) {
				waiting.delete(number); // it has scrolled by
				continue;
			}
			running.add(number);
			run("pictures", number).then((pictures) => {
				kept.set(number, pictures);
				if (kept.size > KEPT) kept.delete(kept.keys().next().value);
				for (const one of waiting.get(number) ?? []) if (one.wanted()) one.done(address(pictures, one.place));
			}, (e) => waiting.get(number)?.forEach((one) => one.failed(e))).finally(() => {
				waiting.delete(number);
				running.delete(number);
				next();
			});
		}
	}

	// The places of the selected photos on the tape.

	const places = document.getElementById("places");
	let selection = 0;
	root.addEventListener("photogrid:selected", async ({ detail }) => {
		const mine = ++selection;
		const entries = [];
		for (const n of detail.slice(0, LISTED)) {
			let one;
			try {
				one = await row(n);
			} catch {
				continue;
			}
			entries.push(placeOf(one));
		}
		if (mine !== selection) return;
		if (detail.length > LISTED) entries.push(text("li", fill(data.words.more, { n: detail.length - LISTED })));
		places.replaceChildren(...entries);
	});

	function text(tag, content) {
		const element = document.createElement(tag);
		element.textContent = content;
		return element;
	}
	function placeOf(one) {
		const entry = document.createElement("li");
		const file = one[FILE] ?? one[PATH], kind = one[KIND] ?? "file";
		if (kind === "file") {
			const link = text("a", file);
			// From the folder _tapeshelf to the top of the tape.
			link.href = "../" + file.split("/").map(encodeURIComponent).join("/");
			link.target = "_blank";
			link.rel = "noopener";
			entry.append(link);
		} else {
			entry.append(text("code", file));
		}
		const note = [];
		if (kind === "pack") note.push(fill(data.words.packed, { name: one[INSIDE] }));
		if (kind === "part") note.push(data.words.part);
		if (one[MISSING]) note.push(data.words[one[MISSING]] ?? "");
		for (const line of note) entry.append(text("span", line));
		return entry;
	}

	photogrid(root, loader);
})();
