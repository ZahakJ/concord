<script>
  // The import wizard: turn a folder of exported channel JSON into this guild's
  // archive, and say what that will cost before it costs anything.
  //
  // Four steps, and the shape of them follows the backend's. Pick names the
  // folder. The bill is the scan — one pass over the directory, no writes, no
  // network — laid out to be READ: totals, then every channel with its own
  // count and span, then the size distribution of the media. Policy is where
  // that gets narrowed, with a live estimate pinned under it so the effect of
  // every change is visible in the same glance as the change. Run starts the
  // job and follows it.
  //
  // The wizard is closable while the import runs. It is a real job on the
  // backend with an id, and reopening this dialog picks the job back up rather
  // than offering to start a second one.
  import RailShell from "./RailShell.svelte";
  import ConfirmDialog from "./ConfirmDialog.svelte";
  import Icon from "../Icon.svelte";
  import EmptyState from "../EmptyState.svelte";
  import InfoDot from "./InfoDot.svelte";
  import PathBrowser from "./PathBrowser.svelte";
  import { S, activeGuild, flash, refreshGuilds, refreshChronicle } from "../lib/state.svelte.js";
  import { acct } from "../lib/pagestore.js";
  import { readRecent, noteRecent, lastFolder, baseName, homeRel } from "../lib/pathpicker.js";
  import { hasPhonePicker, phonePick, releasePhonePick } from "../lib/phonepick.js";
  import { api } from "../lib/api.js";
  import { plural } from "../lib/plural.js";
  import { humanError } from "../lib/errors.js";
  import { tooltip } from "../lib/tooltip.js";
  import {
    TIERS,
    CAPS,
    DEFAULT_UI,
    policyFor,
    estimateLine,
    historyBytes,
    leftBehind,
    histogramBars,
    channelRows,
    sortRows,
    rangeLabel,
    dateInput,
    nanoOfDate,
    fmtBytes,
    fmtCount,
    billNotes,
    replaceNotice,
    sameExport,
    phaseLabel,
    progressPct,
    resultLines,
    clonePlan,
    diskLine,
    diskShort,
  } from "../lib/chronicle.js";

  let { onClose } = $props();

  const g = $derived(activeGuild());

  let step = $state("pick"); // pick | bill | policy | run
  let dir = $state("");
  let scanning = $state(false);
  let scanError = $state("");
  let stats = $state(null);

  // The policy, as the wizard holds it. policyFor() turns this into the object
  // the two RPCs take; nothing else in this file constructs one.
  let ui = $state({ ...DEFAULT_UI, exclude: [] });
  let est = $state(null);
  let estimating = $state(false);

  let sortKey = $state("messages");
  let sortDir = $state(-1);

  let starting = $state(false);
  // Replacing an attached archive is the one irreversible thing this wizard
  // does, so it is asked as its own question rather than carried by the
  // label of the button that also starts an ordinary import.
  let askReplace = $state(false);

  // ---- picking the export ----

  // Where the shell has a chooser of its own (the desktop app's dialogs, the
  // desktop portal or zenity behind a browser-served core, Finder, Explorer,
  // the phone's document picker), the step offers it first. Where it has
  // none, the step IS the in-app browser. A typed path is kept for whoever
  // wants it, one click away.
  let picker = $state(null); // { native, via, home, places }
  let mode = $state("choose"); // choose | browse | type
  let recent = $state(readRecent(acct));
  let chosen = $state(null); // { path, file, export }
  let opening = $state(""); // "folder" | "file" while a chooser is open
  const onPhone = hasPhonePicker();

  $effect(() => {
    api
      .importPicker()
      .then((p) => {
        picker = p;
        if (!p?.native && !onPhone && mode === "choose") mode = "browse";
      })
      .catch(() => {
        picker = { native: false, places: [] };
        if (!onPhone && mode === "choose") mode = "browse";
      });
  });

  const canNative = $derived(onPhone || !!picker?.native);

  // The phone's copy of a picked export (lib/phonepick.js). Closing the wizard
  // without an import running deletes it; a running import's copy is deleted
  // when the run ends (state.svelte.js, "chronicle-import").
  let phoneCopy = false;
  $effect(() => () => {
    if (phoneCopy && !(S.chronImport && !S.chronImportDone && step === "run")) releasePhonePick();
  });

  async function chooseNative(folder) {
    if (opening) return;
    opening = folder ? "folder" : "file";
    scanError = "";
    try {
      const path = onPhone
        ? await phonePick(folder)
        : await api.chooseImportPath(folder, lastFolder(recent));
      if (path) {
        if (onPhone) phoneCopy = true;
        await take({ path, file: !folder });
      }
    } catch (err) {
      scanError = humanError(err);
    } finally {
      opening = "";
    }
  }

  async function take(c) {
    chosen = c;
    dir = c.path;
    await scan();
  }

  // Pick the running job back up. Someone who closed the wizard mid-import and
  // reopened it must land on the progress bar, not on a second Start button —
  // the backend runs one import at a time and would refuse the second anyway,
  // with an error that reads like a bug.
  $effect(() => {
    api
      .chronicleImportStatus("")
      .then((st) => {
        if (st?.running && st.guildId === S.activeGuildId) {
          S.chronImport = st;
          dir = st.dir || dir;
          step = "run";
        }
      })
      .catch(() => {
        /* no import has ever run here */
      });
  });

  async function scan() {
    const path = dir.trim();
    if (!path || scanning) return;
    scanning = true;
    scanError = "";
    try {
      const res = await api.scanChatExport(path);
      stats = res;
      // The phone's copy is deleted after use; it is no place to come back to.
      if (!phoneCopy) recent = noteRecent(acct, path, chosen?.path === path ? chosen.file : /\.json$/i.test(path));
      ui = { ...DEFAULT_UI, exclude: [], source: res?.guild || "" };
      est = null;
      step = "bill";
    } catch (err) {
      // Inline, beside the field it is about. A toast for this would vanish
      // while the reader was still looking at the path they typed.
      scanError = humanError(err);
    } finally {
      scanning = false;
    }
  }

  // ---- the bill ----

  const rows = $derived(sortRows(channelRows(stats, ui.exclude, g?.channels), sortKey, sortDir));
  const merging = $derived(rows.some((r) => r.included && r.landing?.existing));
  const bars = $derived(histogramBars(stats));
  const includedCount = $derived(rows.filter((r) => r.included).length);
  const notExported = $derived(stats ? stats.remoteAttachmentBytes || 0 : 0);

  function toggleSort(key) {
    if (sortKey === key) sortDir = -sortDir;
    else {
      sortKey = key;
      // Names read best A→Z; every count reads best biggest-first.
      sortDir = key === "name" ? 1 : -1;
    }
  }

  function toggleChannel(id) {
    ui.exclude = ui.exclude.includes(id)
      ? ui.exclude.filter((x) => x !== id)
      : [...ui.exclude, id];
  }

  const chanIcon = (type) =>
    /voice/i.test(type || "") ? "speaker" : /forum|thread/i.test(type || "") ? "forum" : "hash";

  // ---- the live estimate ----

  // Debounced, because this fires on every keystroke in a date field and every
  // click of a radio. The call itself is pure arithmetic over the cached scan —
  // no file is touched — so 150ms is about hiding the flicker, not about load.
  let estTimer = 0;
  $effect(() => {
    if (step !== "policy" || !stats) return;
    // Read everything the policy depends on, so the effect re-runs when any of
    // it changes.
    const policy = policyFor($state.snapshot(ui));
    const path = dir;
    clearTimeout(estTimer);
    estTimer = setTimeout(async () => {
      estimating = true;
      try {
        est = await api.estimateChatImport(path, policy);
      } catch (err) {
        est = null;
        flash(err);
      } finally {
        estimating = false;
      }
    }, 150);
    return () => clearTimeout(estTimer);
  });

  const line = $derived(estimateLine(est));
  const behind = $derived(leftBehind(est, stats));

  // ---- running it ----

  async function start() {
    if (starting) return;
    starting = true;
    try {
      S.chronImportDone = null;
      S.chronImport = null;
      held = true;
      clearTimeout(holdTimer);
      holdTimer = setTimeout(() => (held = false), RUN_HOLD_MS);
      await api.importChatExport(S.activeGuildId, dir.trim(), policyFor({ ...$state.snapshot(ui), replace: !!S.chronicle }));
      step = "run";
    } catch (err) {
      flash(err);
    } finally {
      starting = false;
    }
  }

  // A small export imports in a blink, and the screen went from Import
  // straight to Imported with nothing between: the running state is held
  // on screen for a moment, so a press is seen to start something.
  const RUN_HOLD_MS = 1200;
  let held = $state(false);
  let holdTimer = 0;
  $effect(() => () => clearTimeout(holdTimer));
  const prog = $derived(held && S.chronImport?.phase === "done" ? { ...S.chronImport, phase: "attaching", done: 0, total: 0 } : S.chronImport);
  const done = $derived(held ? null : S.chronImportDone);
  const plan = $derived(clonePlan(stats?.clone));
  const hexOr = (c) => (/^#[0-9a-f]{6}$/i.test(c || "") ? c : "var(--text-faint)");
  const pct = $derived(progressPct(prog));

  // Each step starts at its top, in the same box: a step that opened where
  // the last one had been scrolled to read as the dialog jumping.
  let topMark = $state(null);
  $effect(() => {
    void step;
    topMark?.scrollIntoView?.({ block: "nearest" });
  });

  async function finish() {
    await refreshGuilds();
    refreshChronicle(S.activeGuildId);
    onClose();
  }
</script>

<RailShell title="Import a chat archive" wide {onClose}>
  <span class="top-mark" bind:this={topMark} aria-hidden="true"></span>
  {#if !g?.isOwner}
    <!-- The backend refuses this for anyone but the owner, twice over. Saying so
         here is kinder than letting somebody fill in three screens first. -->
    <EmptyState
      icon="lock"
      headline="Only the guild's owner can import an archive"
      sub="The archive is signed by the owner's key — that signature is what lets every other member trust it."
    />
  {:else if step === "pick"}
    <p class="lead">
      A DiscordChatExporter folder, or one channel's <code>.json</code> file. Concord reads it
      once and shows what is in it; nothing is written until you say so.
    </p>

    {#if mode === "browse"}
      <PathBrowser
        start={lastFolder(recent)}
        places={picker?.places || []}
        {recent}
        home={picker?.home || ""}
        onChoose={take}
        cancelLabel={canNative ? "Back" : "Cancel"}
        onCancel={() => (canNative ? (mode = "choose") : onClose())}
      />
    {:else if mode === "type"}
      <label class="fld" for="chron-dir">Path</label>
      <div class="pathrow">
        <!-- svelte-ignore a11y_autofocus -->
        <input
          id="chron-dir"
          type="text"
          placeholder="/path/to/export"
          spellcheck="false"
          bind:value={dir}
          autofocus={!S.isMobile}
          onkeydown={(e) => e.key === "Enter" && ((chosen = null), scan())}
        />
        <button class="primary" disabled={!dir.trim() || scanning} onclick={() => ((chosen = null), scan())}>
          {#if scanning}<span class="spin"></span> Reading…{:else}Read{/if}
        </button>
      </div>
      <p class="hint">
        A path on the machine running Concord, to the export folder or to one exported
        <code>.json</code> file.
      </p>
    {:else}
      <div class="tiles">
        <button class="tile" disabled={!!opening || scanning} onclick={() => chooseNative(true)}>
          <span class="tile-ico"><Icon name="folderOpen" size={22} /></span>
          <span class="tile-t">{opening === "folder" ? "Choosing…" : "Choose a folder"}</span>
          <span class="tile-s">A whole export, with its media and <code>guild.json</code></span>
        </button>
        <button class="tile" disabled={!!opening || scanning} onclick={() => chooseNative(false)}>
          <span class="tile-ico"><Icon name="file" size={22} /></span>
          <span class="tile-t">{opening === "file" ? "Choosing…" : "Choose a file"}</span>
          <span class="tile-s">One exported channel, a <code>.json</code> file</span>
        </button>
      </div>
    {/if}

    {#if mode !== "browse" && recent.length}
      <div class="recent">
        <p class="recent-h">Recent</p>
        {#each recent as r (r.path)}
          <button class="recent-row" disabled={scanning} onclick={() => take({ path: r.path, file: r.file })}>
            <Icon name={r.file ? "file" : "folder"} size={15} />
            <span class="recent-n">{baseName(r.path)}</span>
            <span class="recent-p">{homeRel(r.path, picker?.home)}</span>
            <Icon name="chevron" size={13} />
          </button>
        {/each}
      </div>
    {/if}

    {#if scanning && mode !== "type"}
      <p class="reading" role="status">
        <span class="spin"></span> Reading <strong>{baseName(dir)}</strong>…
      </p>
    {/if}
    {#if scanError}
      <p class="err" role="alert"><Icon name="alert" size={13} /> {scanError}</p>
    {/if}

    <div class="alt-links">
      {#if mode === "type"}
        <button class="textlink" onclick={() => (mode = canNative ? "choose" : "browse")}>
          <Icon name="back" size={13} /> {canNative ? "Back to choosing" : "Back to browsing"}
        </button>
      {:else}
        {#if mode === "choose" && !onPhone}
          <button class="textlink" onclick={() => (mode = "browse")}>
            <Icon name="search" size={13} /> Browse in Concord
          </button>
        {/if}
        <button class="textlink" onclick={() => (mode = "type")}>
          <Icon name="textcursor" size={13} /> Enter a path
        </button>
      {/if}
    </div>
    {#if mode !== "browse"}
      <div class="actions">
        <button class="ghost" onclick={onClose}>Cancel</button>
      </div>
    {/if}
  {:else if step === "bill"}
    {#if !stats?.channels?.length}
      <EmptyState
        icon="folder"
        headline="No channels in that folder"
        sub="Nothing there parsed as a channel export. Check that you pointed at the folder holding the JSON files rather than at one of them."
      />
      <div class="actions">
        <button class="ghost" onclick={() => (step = "pick")}>Back</button>
      </div>
    {:else}
      <!-- The transparency moment. Everything the scan found, before a single
           byte has been written. -->
      <!-- What is in it, as lines to read, not tiles: the numbers set in the
           sentence's own ink, one fact per line. -->
      <ul class="facts" data-testid="import-facts">
        <li><strong>{fmtCount(stats.messages)}</strong> {stats.messages === 1 ? "message" : "messages"} by
          <strong>{fmtCount(stats.authors)}</strong> {stats.authors === 1 ? "author" : "authors"}{#if rangeLabel(stats.firstNano, stats.lastNano)}, {rangeLabel(stats.firstNano, stats.lastNano)}{/if}</li>
        <li>
          {#if stats.localAttachmentBytes}<strong>{fmtBytes(stats.localAttachmentBytes)}</strong> of pictures and files in the folder{:else}No pictures or files in the folder{/if}{#if notExported}; <strong>{fmtBytes(notExported)}</strong> the export only linked to
            <InfoDot
              label="Why are some files missing?"
              text="The export linked to these files instead of saving them. Concord never fetches from the network, so each one becomes a line naming the file and its size."
            />{/if}
        </li>
      </ul>

      {#if billNotes(stats).length}
        <p class="note">{billNotes(stats).join(" ")}</p>
      {/if}

      {#if plan}
        <!-- The dry run of the server itself, from the export's guild.json:
             everything Import will make besides the archive, and what it
             cannot carry, before anything is written. -->
        <div class="sec-head">
          <h4>The server{stats.clone.guildName ? `: ${stats.clone.guildName}` : ""}</h4>
          <span class="muted small">from guild.json</span>
        </div>
        <div class="clone-plan" data-testid="clone-plan">
          <p><strong>Will make:</strong> {plan.made.join(" · ") || "nothing"}.</p>
          {#if plan.art.length}
            <p><strong>Guild look:</strong> the source's {plan.art.join(", ")}.</p>
          {/if}
          {#if plan.slow}
            <p><strong>Slow mode:</strong> kept on {plural(plan.slow, "channel")}.</p>
          {/if}
          {#if plan.roles.length}
            <p class="muted small">
              Roles come with their names, colours and order and with NO permissions. Archived
              authors show their top role's colour and their roles on their card; that is display
              only and grants nothing. Roles for people who join here stay yours to give.
            </p>
            <div class="clone-roles">
              {#each plan.roles.slice(0, 60) as r, i (i)}
                <span class="clone-role"><span class="clone-dot" style:background={hexOr(r.color)}></span>{r.name}</span>
              {/each}
              {#if plan.roles.length > 60}<span class="muted small">and {plan.roles.length - 60} more</span>{/if}
            </div>
          {/if}
          {#if plan.behind.length}
            <p class="muted small"><strong>Cannot come:</strong> {plan.behind.join("; ")}.</p>
          {/if}
        </div>
      {/if}

      <div class="sec-head">
        <h4>Channels</h4>
        <span class="muted small">{includedCount} of {plural(rows.length, "channel")} selected</span>
      </div>
      {#if merging}
        <p class="note">
          Channels are matched by name. A channel that lands in an existing one puts its history above that
          channel's own, and Import cannot be undone.
        </p>
      {/if}
      <div class="tbl">
        <div class="thead">
          <span class="c-inc"><span class="sr-only">Include</span></span>
          <button class="c-name th" onclick={() => toggleSort("name")}>
            Channel {#if sortKey === "name"}<span class="caret"><span style="display:inline-flex;rotate:{sortDir < 0 ? '90deg' : '-90deg'}"><Icon name="chevron" size={10} /></span></span>{/if}
          </button>
          <button class="c-num th" onclick={() => toggleSort("messages")}>
            Messages {#if sortKey === "messages"}<span class="caret"><span style="display:inline-flex;rotate:{sortDir < 0 ? '90deg' : '-90deg'}"><Icon name="chevron" size={10} /></span></span
              >{/if}
          </button>
          <span class="c-range th">Dates</span>
          <span class="c-land th">Lands in</span>
          <button
            class="c-num th"
            onclick={() => toggleSort("attachmentBytes")}
          >
            Media {#if sortKey === "attachmentBytes"}<span class="caret"
                ><span style="display:inline-flex;rotate:{sortDir < 0 ? '90deg' : '-90deg'}"><Icon name="chevron" size={10} /></span></span
              >{/if}
          </button>
        </div>
        {#each rows as r (r.id)}
          <label class="trow" class:off={!r.included}>
            <span class="c-inc">
              <input
                type="checkbox"
                checked={r.included}
                onchange={() => toggleChannel(r.id)}
                aria-label="Include {r.name}"
              />
            </span>
            <span class="c-name">
              <Icon name={chanIcon(r.type)} size={12} />
              <span class="cn">{r.name}</span>
            </span>
            <span class="c-num">{fmtCount(r.messages)}</span>
            <span class="c-range">{rangeLabel(r.firstNano, r.lastNano) || "—"}</span>
            <span class="c-land" class:reuse={r.landing?.existing}>{r.landing?.label}</span>
            <span class="c-num c-media">
              {r.attachmentBytes ? fmtBytes(r.attachmentBytes) : "—"}
              {#if r.attachmentBytes && r.localAttachmentBytes}
                <em>{fmtBytes(r.localAttachmentBytes)} in the folder</em>
              {/if}
            </span>
          </label>
        {/each}
      </div>

      {#if stats.attachments > 0}
        <div class="sec-head">
          <h4>Attachment sizes</h4>
          <span class="muted small">{plural(stats.attachments, "file")}</span>
        </div>
        <div class="hist">
          {#each bars as b (b.label)}
            <div class="hrow">
              <span class="hl">{b.label}</span>
              <!-- A bucket with nothing in it draws nothing. min-width on the
                   fill (which keeps a 0.2% bar visible) would otherwise give
                   every empty size class a permanent 2px stub. -->
              <span class="hbar">
                {#if b.count > 0}<span class="hfill" style="width:{b.pct}%"></span>{/if}
              </span>
              <span class="hn">{fmtCount(b.count)}</span>
            </div>
          {/each}
        </div>
        <p class="hint">
          The size limit on the next screen cuts across these buckets — that is what makes
          "images only, under 5 MB" a different number from "everything".
        </p>
      {/if}

      <div class="actions">
        <button class="ghost" onclick={() => (step = "pick")}>Back</button>
        <button class="primary" disabled={!includedCount} onclick={() => (step = "policy")}>
          Choose what to keep
        </button>
      </div>
    {/if}
  {:else if step === "policy"}
    <div class="pol">
      <!-- The archive's name first, as one labelled field: at the foot of the
           page it sat under the fold as a heading with nothing under it
           (walkthrough 005). -->
      <label class="lblrow">
        <span class="lblname">Archive name</span>
        <input class="lbl" type="text" placeholder="Where this history came from" bind:value={ui.source} />
      </label>
      <p class="hint">Every member sees this beside the archive. The export's own name is filled in.</p>
      <div class="sec-head"><h4>Dates</h4></div>
      <div class="dates">
        <label class="dfld">
          <span>From</span>
          <input
            type="date"
            value={dateInput(ui.fromNano)}
            onchange={(e) => (ui.fromNano = nanoOfDate(e.currentTarget.value))}
          />
        </label>
        <label class="dfld">
          <span>To</span>
          <input
            type="date"
            value={dateInput(ui.toNano ? ui.toNano - 1 : 0)}
            onchange={(e) => (ui.toNano = nanoOfDate(e.currentTarget.value, true))}
          />
        </label>
        {#if ui.fromNano || ui.toNano}
          <button class="ghost tiny" onclick={() => ((ui.fromNano = 0), (ui.toNano = 0))}>
            Clear
          </button>
        {/if}
      </div>
      <p class="hint">Leave both empty to take the whole history the folder holds.</p>

      <div class="sec-head"><h4>Attachments</h4></div>
      {#each TIERS as t (t.id)}
        <label class="radio">
          <input type="radio" name="tier" value={t.id} bind:group={ui.tier} />
          <span class="rtext">
            <span class="rt">{t.label}</span>
            <span class="rs">{t.hint}</span>
          </span>
        </label>
      {/each}
      {#if ui.tier !== "none"}
        <!-- Four fixed values, so a segmented control rather than OS chrome:
             a native <select> sitting among custom radio cards is the one
             control on this screen that says a different app made it. -->
        <div class="capfld">
          <span>Skip anything larger than</span>
          <div class="seg" role="radiogroup" aria-label="Attachment size cap">
            {#each CAPS as c (c.bytes)}
              <button
                type="button"
                role="radio"
                aria-checked={ui.cap === c.bytes}
                class:sel={ui.cap === c.bytes}
                onclick={() => (ui.cap = c.bytes)}
              >{c.label}</button>
            {/each}
          </div>
        </div>
      {/if}

      <div class="sec-head"><h4>Extras</h4></div>
      <label class="chk">
        <input type="checkbox" bind:checked={ui.reactions} />
        <span class="rtext">
          <span class="rt">Keep reactions</span>
          <span class="rs">Shown as counts — archived messages can't be reacted to.</span>
        </span>
      </label>
      <!-- Only when the export brought emoji: a choice about nothing was a
           checkbox cut off at the pane's edge (walkthrough 005). -->
      {#if stats?.emoji?.length}
        <label class="chk">
          <input type="checkbox" bind:checked={ui.emoji} />
          <span class="rtext">
            <span class="rt">Import custom emoji</span>
            <span class="rs">
              {plural(stats.emoji.filter((e) => e.local && e.sanitized).length, "emoji")} can come
              across; the rest were links rather than files.
            </span>
          </span>
        </label>
      {/if}

    </div>

    <!-- The estimate, pinned. Fixed height on purpose: it recomputes on every
         change, and a line that grows from one row to two would shove the
         buttons under the reader's cursor mid-click. -->
    <div class="est" class:stale={estimating} aria-live="polite">
      <span class="est-main">{line || " "}</span>
      <span class="est-sub">{behind.text || " "}</span>
    </div>

    {#if diskLine(est)}
      <p class="note" class:err={diskShort(est)} role="note" data-testid="disk-line">{diskLine(est)}</p>
    {/if}
    {#if S.chronicle}<p class="note" role="note">{replaceNotice(S.chronicle, stats?.guild, stats?.guildId)}</p>{/if}
    <div class="actions">
      <button class="ghost" onclick={() => (step = "bill")}>Back</button>
      <button
        class="primary"
        disabled={starting || !est?.messages || diskShort(est)}
        onclick={() => (S.chronicle ? (askReplace = true) : start())}
      >
        {#if starting}<span class="spin"></span> Starting…{:else}{S.chronicle ? (sameExport(S.chronicle, stats?.guild, stats?.guildId) ? "Update the archive…" : "Replace and import…") : "Import"}{/if}
      </button>
    </div>
  {:else}
    <!-- Run. -->
    {#if prog?.phase === "failed" || done?.error}
      <EmptyState
        icon="alert"
        headline="The import stopped"
        sub={done?.error || "Nothing was attached to this guild."}
      />
      <div class="actions">
        <button class="primary" onclick={() => (step = "pick")}>Try again</button>
      </div>
    {:else if prog?.phase === "done" && done?.result}
      <div class="sec-head"><h4>Imported</h4></div>
      <ul class="reslist">
        {#if done.result.attachmentsMissing > 0}
          <p class="err" role="alert" data-testid="import-missing">
            <Icon name="alert" size={13} /> {fmtCount(done.result.attachmentsMissing)} of the files this import wrote are not on this
            device. Members will see those as missing. Free some space and import the archive again.
          </p>
        {/if}
        {#each resultLines(done.result, est ? historyBytes(est) : 0) as l (l)}
          <li><Icon name="check" size={12} /> {l}</li>
        {/each}
      </ul>
      <p class="hint">
        Scroll up in those channels and the old history continues above their own. Other members
        get it the same way, a stretch at a time, as they scroll back.
      </p>
      <div class="actions">
        <button class="primary" onclick={finish}>Done</button>
      </div>
    {:else}
      <div class="sec-head" data-testid="import-running"><h4>Importing{est?.messages ? ` ${fmtCount(est.messages)} ${est.messages === 1 ? "message" : "messages"}` : ""}</h4></div>
      <p class="lead">
        {phaseLabel(prog?.phase)}{prog?.channel ? ` · #${prog.channel}` : ""}
      </p>
      <div
        class="bar"
        class:indeterminate={pct < 0}
        role="progressbar"
        aria-valuemin="0"
        aria-valuemax="100"
        aria-valuenow={pct < 0 ? undefined : Math.round(pct)}
        aria-label="Import progress"
      >
        <span class="fill" style={pct < 0 ? "" : `width:${pct}%`}></span>
      </div>
      <p class="muted small counts">
        {#if prog?.total > 0}
          {fmtCount(prog.done)} of {fmtCount(prog.total)}
        {:else}
          Working…
        {/if}
      </p>
      <p class="hint">
        This runs in the background. You can close this and keep using Concord — you'll be
        told when it lands.
      </p>
    {/if}
  {/if}
</RailShell>

{#if askReplace && S.chronicle}
  <ConfirmDialog
    title={sameExport(S.chronicle, stats?.guild, stats?.guildId)
      ? `Update “${S.chronicle.source || "the imported archive"}”?`
      : `Replace “${S.chronicle.source || "the imported archive"}”?`}
    body={sameExport(S.chronicle, stats?.guild, stats?.guildId)
      ? replaceNotice(S.chronicle, stats?.guild, stats?.guildId)
      : `${replaceNotice(S.chronicle)} This can't be undone.`}
    confirmLabel={sameExport(S.chronicle, stats?.guild, stats?.guildId) ? "Update the archive" : "Replace and import"}
    danger={!sameExport(S.chronicle, stats?.guild, stats?.guildId)}
    onConfirm={() => {
      askReplace = false;
      start();
    }}
    onClose={() => (askReplace = false)}
  />
{/if}

<style>
  .top-mark {
    display: block;
    height: 0;
  }
  .lead {
    margin: 0;
    font-size: var(--fs-ui);
    line-height: 1.55;
    color: var(--text-muted);
  }
  .hint {
    margin: 0;
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-faint);
  }
  .hint code,
  .lead code {
    font-family: var(--mono-font);
    background: var(--bg-2);
    border-radius: var(--radius-sm);
    padding: 0 4px;
  }
  .clone-plan {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    padding: var(--sp-2) var(--sp-3);
    border-radius: 10px;
    background: var(--bg-2);
    margin-bottom: var(--sp-2);
  }
  .clone-plan p {
    margin: 0;
  }
  .clone-roles {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1);
  }
  .clone-role {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 2px 8px;
    border-radius: 999px;
    font-size: var(--fs-small);
    background: var(--bg-3);
  }
  .clone-dot {
    width: 9px;
    height: 9px;
    border-radius: 50%;
  }
  /* Information, in the page's own quiet ink. Amber is kept for something
     wrong; a merge by name or a disk that has room is not. */
  .note {
    margin: 0;
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .err {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    margin: 0;
    font-size: var(--fs-small);
    color: var(--danger-text);
  }
  .fld {
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .pathrow {
    display: flex;
    gap: var(--sp-2);
  }
  .pathrow input {
    flex: 1;
    min-width: 0;
    font-family: var(--mono-font);
    font-size: var(--fs-compact);
  }
  .tiles {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: var(--sp-3);
  }
  .tile {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--sp-1);
    padding: var(--sp-4);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    background: var(--bg-1);
    color: var(--text);
    text-align: left;
    cursor: pointer;
    transition:
      border-color var(--dur-quick) var(--ease-out),
      background var(--dur-quick) var(--ease-out),
      transform var(--dur-quick) var(--ease-out);
  }
  .tile:hover:not(:disabled) {
    border-color: var(--accent);
    background: var(--bg-2);
  }
  .tile:active:not(:disabled) {
    transform: scale(0.985);
  }
  .tile:disabled {
    opacity: 0.6;
    cursor: default;
  }
  .tile-ico {
    display: grid;
    place-items: center;
    width: 40px;
    height: 40px;
    margin-bottom: var(--sp-2);
    border-radius: var(--radius-md);
    background: var(--accent-soft);
    color: var(--accent);
  }
  .tile-t {
    font-size: var(--fs-ui);
    font-weight: 600;
  }
  .tile-s {
    font-size: var(--fs-small);
    line-height: 1.45;
    color: var(--text-faint);
  }
  .tile-s code,
  .hint code {
    font-family: var(--mono-font);
    font-size: 0.92em;
  }
  .recent {
    display: flex;
    flex-direction: column;
    gap: 1px;
  }
  .recent-h {
    margin: 0 0 4px;
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .recent-row {
    display: grid;
    grid-template-columns: 16px auto minmax(0, 1fr) 14px;
    align-items: center;
    gap: var(--sp-2);
    padding: 7px var(--sp-2);
    border: 0;
    border-radius: var(--radius-sm);
    background: none;
    color: var(--text-muted);
    text-align: left;
    cursor: pointer;
  }
  .recent-row:hover:not(:disabled) {
    background: var(--bg-2);
    color: var(--text);
  }
  .recent-n {
    font-size: var(--fs-compact);
    font-weight: 600;
    color: var(--text);
    white-space: nowrap;
  }
  .recent-p {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-family: var(--mono-font);
    font-size: var(--fs-small);
    color: var(--text-faint);
  }
  .reading {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    margin: 0;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .alt-links {
    display: flex;
    flex-wrap: wrap;
    justify-content: flex-end;
    gap: var(--sp-1) var(--sp-4);
  }
  .textlink {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 4px 2px;
    border: 0;
    background: none;
    color: var(--text-muted);
    font-size: var(--fs-small);
    cursor: pointer;
  }
  .textlink:hover {
    color: var(--accent);
  }
  @media (max-width: 640px) {
    .tiles {
      grid-template-columns: 1fr;
    }
    .tile {
      display: grid;
      grid-template-columns: 40px 1fr;
      column-gap: var(--sp-3);
      row-gap: 2px;
      padding: var(--sp-3);
    }
    .tile-ico {
      grid-row: span 2;
      margin: 0;
    }
  }
  .sec-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--sp-2);
    margin-top: var(--sp-2);
  }
  .sec-head h4 {
    margin: 0;
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-faint);
  }
  .small {
    font-size: var(--fs-small);
  }

  /* ---- the bill ---- */
  .facts {
    margin: 0;
    padding: 0;
    list-style: none;
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    font-size: var(--fs-ui);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .facts strong {
    color: var(--text);
    font-weight: 650;
    font-variant-numeric: tabular-nums;
  }
  .tbl {
    display: flex;
    flex-direction: column;
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    /* Clips the rounded corner off the first and last row's fill. */
    overflow: hidden;
    /* …and `overflow: hidden` is also what makes this shrinkable: it zeroes the
       automatic minimum size, so as a child of the dialog's own column flexbox
       the table collapsed to a 8px sliver the moment the content was taller
       than a phone sheet. The dialog is the scroller; nothing inside it should
       be squeezed to make the content fit. */
    flex: none;
    background: var(--bg-2);
  }
  .thead,
  .trow {
    display: grid;
    /* The railed pane is ~770px. Name stays the scan column; Lands in is why
       this table grew a sixth column — matching by name used to be silent
       until after the import. Media is the export's own figure, with
       "in the folder" underneath for what is actually present. Dates is wide
       enough for "Mar 2021 – Mar 2022" whole: at 92px it was cut. */
    grid-template-columns: 22px minmax(0, 1fr) 72px 9.5rem minmax(7rem, 1fr) 64px;
    align-items: center;
    gap: var(--sp-1) var(--sp-3);
    padding: 6px var(--sp-2);
  }
  .thead {
    background: var(--bg-3);
    border-bottom: 1px solid var(--border);
  }
  .th {
    white-space: nowrap;
    background: transparent;
    border: none;
    padding: 0;
    color: var(--text-faint);
    font-size: var(--fs-small);
    font-weight: 600;
    text-align: left;
    cursor: pointer;
  }
  button.th:hover {
    color: var(--text);
  }
  .caret {
    font-size: var(--fs-micro);
  }
  .trow {
    font-size: var(--fs-compact);
    border-bottom: 1px solid var(--hairline, var(--border));
    cursor: pointer;
  }
  .trow:last-child {
    border-bottom: none;
  }
  @media (pointer: fine) {
    .trow:hover {
      background: var(--bg-3);
    }
  }
  .trow.off {
    opacity: 0.45;
  }
  .c-name {
    display: flex;
    align-items: center;
    gap: 5px;
    min-width: 0;
    color: var(--text);
  }
  .cn {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .c-num {
    text-align: right;
    font-variant-numeric: tabular-nums;
    color: var(--text-muted);
  }
  button.c-num {
    text-align: right;
  }
  .c-range,
  .c-land {
    color: var(--text-faint);
    font-size: var(--fs-tiny);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .c-land.reuse {
    color: var(--text);
  }
  .c-media em {
    display: block;
    font-style: normal;
    font-size: var(--fs-micro);
    color: var(--text-faint);
  }
  /* Under a phone's width the span, landing and media drop under the name
     rather than crushing it to three letters. */
  @media (max-width: 620px) {
    .thead {
      grid-template-columns: 22px minmax(0, 1fr) 74px;
    }
    .thead .c-range,
    .thead .c-land,
    .thead .c-num:last-child {
      display: none;
    }
    .trow {
      grid-template-columns: 22px minmax(0, 1fr) 74px;
    }
    .trow .c-range,
    .trow .c-land,
    .trow .c-num:last-child {
      grid-column: 2 / -1;
      text-align: left;
    }
  }

  .hist {
    display: flex;
    flex-direction: column;
    gap: 5px;
  }
  .hrow {
    display: grid;
    grid-template-columns: 68px 1fr 52px;
    align-items: center;
    gap: var(--sp-2);
    font-size: var(--fs-tiny);
    color: var(--text-muted);
  }
  .hl {
    font-variant-numeric: tabular-nums;
  }
  .hbar {
    height: 8px;
    border-radius: 999px;
    background: var(--bg-3);
    overflow: hidden;
  }
  .hfill {
    display: block;
    height: 100%;
    border-radius: 999px;
    background: var(--accent);
    min-width: 2px;
  }
  .hn {
    text-align: right;
    font-variant-numeric: tabular-nums;
  }

  /* ---- policy ---- */
  /* The policy controls scroll inside their own pane rather than scrolling the
     dialog, so the estimate below them and the Import button below that are on
     screen the whole time somebody is changing the policy. Without it the one
     line whose entire job is to react to these controls sat two screens down on
     a phone. min-height:0 is what lets a flex child be smaller than its content
     at all; the pane only shrinks when the dialog has hit its own ceiling. */
  .pol {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    flex: 1 1 auto;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    /* The scrollbar would otherwise sit on top of the radio cards' right edge. */
    padding-right: 2px;
    /* The list runs under a soft edge rather than stopping mid-checkbox, and
       its last row can scroll clear of it (walkthrough 005). */
    padding-bottom: var(--sp-5);
    -webkit-mask-image: linear-gradient(to bottom, #000 calc(100% - 28px), transparent);
    mask-image: linear-gradient(to bottom, #000 calc(100% - 28px), transparent);
  }
  .dates {
    display: flex;
    align-items: flex-end;
    gap: var(--sp-2);
    flex-wrap: wrap;
  }
  .dfld {
    display: flex;
    flex-direction: column;
    gap: 3px;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .tiny {
    padding: 4px 10px;
    font-size: var(--fs-small);
  }
  /* A list of choices, not a stack of cards: the control and its words. */
  .radio,
  .chk {
    display: flex;
    align-items: flex-start;
    gap: var(--sp-2);
    padding: var(--sp-1) 0;
    cursor: pointer;
  }
  .radio:has(input:checked) .rt {
    color: var(--text);
  }
  .radio:not(:has(input:checked)) .rt {
    color: var(--text-muted);
    font-weight: 500;
  }
  .radio input,
  .chk input {
    margin-top: 2px;
    flex-shrink: 0;
  }
  .rtext {
    display: flex;
    flex-direction: column;
    gap: 1px;
    min-width: 0;
  }
  .rt {
    font-size: var(--fs-ui);
    font-weight: 600;
  }
  .rs {
    font-size: var(--fs-small);
    color: var(--text-faint);
    line-height: 1.45;
  }
  /* The app's segmented control, same skin as the channel-settings slow-mode
     row and the mute picker. */
  /* Words, the chosen one inked and underlined: Segmented's look. */
  .seg {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1) var(--sp-4);
  }
  .seg button {
    padding: 6px 2px;
    font-size: var(--fs-small);
    font-weight: 500;
    background: transparent;
    border: 0;
    color: var(--text-muted);
    border-radius: 0;
  }
  .seg button:hover {
    color: var(--text);
  }
  .seg button.sel {
    color: var(--text);
    font-weight: 600;
    box-shadow: inset 0 -2px 0 var(--accent-hover);
  }
  /* The two date fields are the platform's — a full date picker is its own
     component and the native one is correct in the reader's own locale — but
     they wear the app's field, so they stop reading as borrowed chrome. */
  .dates input[type="date"] {
    padding: 7px 9px;
    font-size: var(--fs-ui);
    font-family: inherit;
    background: var(--field);
    color: var(--text);
    border-radius: var(--radius-sm);
  }
  .capfld {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--sp-2);
    font-size: var(--fs-ui);
    color: var(--text-muted);
  }
  .lblrow {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
  }
  .lblname {
    flex: none;
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .lbl {
    flex: 1;
    min-width: 0;
    width: 100%;
  }

  /* The estimate line. Two rows, always — the second is empty when a policy
     leaves nothing behind, and reserving it is what stops the buttons moving. */
  .est {
    display: flex;
    flex-direction: column;
    justify-content: center;
    gap: 2px;
    flex: none;
    min-height: 52px;
    margin-top: var(--sp-2);
    padding: var(--sp-2) 0 0;
    border-top: 1px solid var(--hairline, var(--border));
    transition: opacity var(--dur-standard) ease;
  }
  .est.stale {
    opacity: 0.55;
  }
  .est-main {
    font-size: var(--fs-ui);
    font-weight: 600;
  }
  .est-sub {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }

  /* ---- run ---- */
  .bar {
    height: 8px;
    border-radius: 999px;
    background: var(--bg-3);
    overflow: hidden;
  }
  .fill {
    display: block;
    height: 100%;
    border-radius: 999px;
    background: var(--accent);
    /* Progress, not a state change — see ModalChronicle. */
    transition: width 0.3s ease;
  }
  /* No total to divide by (signing, attaching): a sweep, rather than a
     percentage nobody computed. */
  .bar.indeterminate .fill {
    width: 35%;
    animation: sweep 1.2s ease-in-out infinite;
  }
  @keyframes sweep {
    from {
      transform: translateX(-100%);
    }
    to {
      transform: translateX(300%);
    }
  }
  :global(:root[data-motion="reduced"]) .bar.indeterminate .fill {
    animation: none;
    width: 100%;
    opacity: 0.5;
  }
  .counts {
    margin: 0;
    font-variant-numeric: tabular-nums;
  }
  .reslist {
    margin: 0;
    padding: 0;
    list-style: none;
    display: flex;
    flex-direction: column;
    gap: 5px;
  }
  .reslist li {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    font-size: var(--fs-ui);
    color: var(--text-muted);
  }
  .reslist :global(svg) {
    color: var(--ok-text, var(--accent));
    flex-shrink: 0;
  }
  .spin {
    display: inline-block;
    width: 12px;
    height: 12px;
    border: 2px solid color-mix(in srgb, currentColor 35%, transparent);
    border-top-color: currentColor;
    border-radius: 50%;
    animation: spin 0.7s linear infinite;
    vertical-align: -1px;
    margin-right: var(--sp-1);
  }
  @keyframes spin {
    to {
      transform: rotate(360deg);
    }
  }
  :global(:root[data-motion="reduced"]) .spin {
    animation: none;
  }
</style>
