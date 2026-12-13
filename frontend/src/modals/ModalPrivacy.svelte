<script>
  import Caution from "./Caution.svelte";
  import Icon from "../Icon.svelte";
  // Privacy & safety: the switches whose defaults are deliberate, each with the
  // reason it's set that way. These used to sit in the main Settings list with
  // their paragraphs attached, which is what made that list a wall.
  import { onMount } from "svelte";
  import Select from "../Select.svelte";
  import { peekAllowChanged } from "../lib/peekroom.js";
  import { NOTIFY_MODES, normalizeNotifyMode } from "../lib/notifprivacy.js";
  import { LINK_CARDS, sendingCards, cardChoiceNote, CARD_PREF, cardChoice } from "../lib/linkcard.js";
  import RailShell from "./RailShell.svelte";
  import ConfirmDialog from "./ConfirmDialog.svelte";
  import ModalWipeDevice from "./ModalWipeDevice.svelte";
  import SettingsSection from "./SettingsSection.svelte";
  import SettingRow from "./SettingRow.svelte";
  import { api } from "../lib/api.js";
  import { hasOwnStun } from "../lib/callice.js";
  import {
    bioState,
    enableBiometric,
    disableBiometric,
    lockWindow,
    setLockWindow,
    LOCK_WINDOWS,
  } from "../lib/biometric.js";
  import { humanError } from "../lib/errors.js";
  import { S, setPref, flash, setOffDeviceSearch } from "../lib/state.svelte.js";
  import { refreshReadReceiptsSetting } from "../lib/receipts.svelte.js";

  let { onClose } = $props();

  // TURN is an optional extra on the rendezvous, not the rendezvous itself.
  // The switch stays a preference either way: greying it out locked people
  // out of a privacy control (and left it stuck on if they had already
  // flipped it) without saying why. The note under the row is the honest bit.
  let mediaRelay = $state(null);
  // Whether the rendezvous answers STUN itself (then no public server is asked).
  let ownStun = $state(false);
  // Fingerprint unlock and App Lock (phone). Both live outside the page: the
  // core holds App Lock and the keystore's slot, the phone holds the key.
  let bio = $state({ available: false, enrolled: false });
  let appLockOn = $state(false);
  let askBioPass = $state(false);
  let bioPass = $state("");
  let bioBusy = $state(false);
  // Seconds Concord opens with no prompt after the phone's unlock (0: every
  // open); null off the phone or on an older shell.
  let lockWin = $state(null);
  async function refreshBio() {
    if (!S.isMobile) return;
    bio = await bioState();
    lockWin = await lockWindow();
    try {
      appLockOn = !!(await api.appLock())?.on;
    } catch {
      appLockOn = false;
    }
    window.dispatchEvent(new CustomEvent("concord:applock", { detail: { on: appLockOn } }));
  }
  async function toggleBio() {
    if (bioBusy) return;
    if (!bio.enrolled) {
      askBioPass = !askBioPass;
      bioPass = "";
      return;
    }
    bioBusy = true;
    try {
      await disableBiometric();
      flash("Fingerprint unlock is off.", "info");
    } catch (err) {
      flash(humanError(err), "error");
    } finally {
      bioBusy = false;
      await refreshBio();
    }
  }
  async function enrolBio() {
    if (!bioPass || bioBusy) return;
    bioBusy = true;
    const code = await enableBiometric(bioPass);
    bioPass = "";
    bioBusy = false;
    if (code === "ok") {
      askBioPass = false;
      flash("Fingerprint unlock is on.", "info");
    } else if (code !== "cancelled") {
      flash("Fingerprint unlock wasn't turned on. Check your passphrase and try again.", "error");
    }
    await refreshBio();
  }
  async function chooseLockWindow(seconds) {
    if (bioBusy || seconds === lockWin) return;
    bioBusy = true;
    const code = await setLockWindow(seconds);
    bioBusy = false;
    if (code !== "ok" && code !== "cancelled") flash("The lock time wasn't changed. Try again.", "error");
    await refreshBio();
  }
  async function toggleAppLock() {
    try {
      await api.setAppLock(!appLockOn);
    } catch (err) {
      flash(humanError(err), "error");
    }
    await refreshBio();
  }

  // "Carry my own calls through this computer": { available, on } from the
  // core; available only on a desktop, which is what can serve.
  let ownRelay = $state(null);
  async function toggleOwnRelay() {
    const on = !ownRelay?.on;
    try {
      await api.setMediaRelay(on);
      ownRelay = { ...ownRelay, on };
    } catch (err) {
      flash(humanError(err), "error");
    }
  }

  onMount(async () => {
    refreshBio();
    api
      .webAddressMode()
      .then((m) => (webAddress = { available: !!m?.available, perLaunch: !!m?.perLaunch }))
      .catch(() => {});
    api
      .getMediaRelay()
      .then((r) => (ownRelay = r))
      .catch(() => {});
    try {
      const cfg = await api.callIceServers();
      mediaRelay = cfg?.relayAvailable === true;
      ownStun = hasOwnStun(cfg?.iceServers);
    } catch {
      mediaRelay = false;
    }
  });

  // Empty trash: irreversibly scrub retained bodies of deleted messages so a
  // moderator can no longer reveal any of them on this device.
  let purging = $state(false);
  // Rendered locally, NOT pushed through S.modal. App.svelte renders one modal
  // from a single {#if} chain, so setting S.modal here REPLACES this panel —
  // and ConfirmDialog's own onClose then clears S.modalStack, so cancelling a
  // confirmation reached via Settings → Privacy dropped you all the way back to
  // the chat pane. Layering the component keeps the panel and its trail intact.
  let confirmPurge = $state(false);
  // Same reasoning: layered, not pushed through S.modal, so cancelling the
  // erase leaves you standing in Privacy & safety rather than back in the chat.
  let confirmWipe = $state(false);
  async function emptyTrash() {
    confirmPurge = false;
    purging = true;
    try {
      const n = await api.emptyTrash("");
      flash(`Erased ${n} deleted message${n === 1 ? "" : "s"}`, "success");
    } catch (err) {
      flash(err);
    } finally {
      purging = false;
    }
  }

  // The browser build's own address (main_web_origin.go): kept for this
  // install, or new at every launch for a computer shared with other people.
  let webAddress = $state({ available: false, perLaunch: false });
  async function togglePerLaunch() {
    const on = !webAddress.perLaunch;
    try {
      await api.setWebAddressPerLaunch(on);
      webAddress = { ...webAddress, perLaunch: on };
    } catch (err) {
      flash(err);
    }
  }

  let richPresence = $state(false);
  // Linux (and the Linux web build) can read MPRIS now-playing today.
  const richPresenceSupported = /linux|x11/i.test(navigator.userAgent);
  async function toggleRichPresence() {
    richPresence = !richPresence;
    try {
      await api.setRichPresence(richPresence);
    } catch (err) {
      richPresence = !richPresence; // revert on failure
      flash(err);
    }
  }
  // Typing indicators are off by default and reciprocal (see
  // internal/app/typing.go): off means you neither send nor see them.
  let typing = $state(false);
  async function toggleTyping() {
    typing = !typing;
    try {
      await api.setTypingEnabled(typing);
    } catch (err) {
      typing = !typing; // revert on failure
      flash(err);
    }
  }

  // Read receipts are opt-in and mutual, like typing indicators: off means you
  // send none and see none. Delivered ticks are not behind this switch.
  let readReceipts = $state(false);
  async function toggleReadReceipts() {
    readReceipts = !readReceipts;
    try {
      await api.setReadReceiptsEnabled(readReceipts);
      refreshReadReceiptsSetting();
    } catch (err) {
      readReceipts = !readReceipts; // revert on failure
      flash(err);
    }
  }

  // Post-quantum mailbox (internal/app/mailboxpq.go). Offline messages travel
  // in hybrid envelopes between updated devices. With require_pq on, a
  // classical one is held here instead of delivered; off, it is delivered,
  // and one from a device that had moved to hybrid is listed as a record.
  let requirePQ = $state(false);
  let mbxRecords = $state([]);
  const heldRecords = $derived(mbxRecords.filter((r) => r.held));
  const downgradeRecords = $derived(mbxRecords.filter((r) => !r.held));
  async function loadMailboxRecords() {
    try {
      mbxRecords = (await api.mailboxRecords()) || [];
    } catch {
      mbxRecords = [];
    }
  }
  async function toggleRequirePQ() {
    requirePQ = !requirePQ;
    try {
      await api.setMailboxRequirePQ(requirePQ);
    } catch (err) {
      requirePQ = !requirePQ;
      flash(err);
    }
  }
  async function mailboxAct(fn, id) {
    try {
      await fn(id);
    } catch (err) {
      flash(err);
    }
    loadMailboxRecords();
  }

  (async () => {
    try {
      requirePQ = await api.mailboxRequirePQ();
    } catch {
      /* older backend */
    }
    loadMailboxRecords();
    try {
      readReceipts = await api.readReceiptsEnabled();
    } catch {
      /* older backend: receipts stay off */
    }
    try {
      richPresence = await api.richPresenceEnabled();
    } catch {
      /* older backend: the switch just starts off */
    }
    try {
      typing = await api.typingEnabled();
    } catch {
      /* older backend: the switch just starts off */
    }
  })();
</script>

<RailShell title="Privacy &amp; safety" here="privacy" {onClose}>
  <SettingsSection
    label="What leaves this device"
    desc="What the people you talk to can see about you."
    info="Two things about your messages in DMs and group DMs are shared, and only there (never in guild channels). Delivered ticks are always on: when a device of the person you wrote to has received and decrypted your message, it tells your devices so, inside the same end-to-end encrypted conversation. Which channels you have read, and when, still stays on your own devices unless you switch on Read receipts below."
  >
    <SettingRow
      icon="edit"
      title="Typing indicators"
      exposes="On: people you talk to see that you are typing, never what"
      sub="Show others when you're typing, and see when they are"
      info="Off by default. When on, people in a conversation with you see while you are typing, and you see when they are. It is only that you are typing: never what, never how much. It works both ways, so with it off you neither send nor see it. It is shared across your own devices. Off on both sides is the norm. Both ways relies on the other person's app: with yours on, someone whose app was changed to ignore their own switch could still see you typing."
      checked={typing}
      onclick={toggleTyping}
    />
    <SettingRow
      icon="check"
      title="Read receipts"
      exposes="On: people in your DMs see when you have read them"
      sub="Tell people in DMs when you've read their message — and see when they've read yours"
      info="Off by default. They go both ways: with this on, your devices tell the sender of a DM or group DM message that you have read it, and you see who has read yours. Switch it off and you stop sending them and stop seeing them; anything others sent you while it was on is discarded. Turning it on never reports what you already read while it was off. It applies to every one of your devices, to DMs and group DMs only, and the receipt travels inside the end-to-end encrypted conversation, rounded to the second. Delivered ticks are separate and always on: they only say a message arrived on a device, not that you looked at it. Both ways relies on the other person's app: with yours on, someone whose app was changed to ignore their own switch could still see that you read their messages."
      checked={readReceipts}
      onclick={toggleReadReceipts}
    />
    {#if LINK_CARDS}
      <SettingRow
        icon="screen"
        title="Preview cards for links you send"
        exposes="On: each site you link sees your IP when you send"
        sub={cardChoiceNote(cardChoice(S.prefs))}
        info="When on, your device loads a link's page once, at the moment you send it: for YouTube and Vimeo their oEmbed service, for other sites the page and the host of its picture. They see your IP address, as if you had opened the link. The title, the site's name and a small cleaned copy of the picture go inside your encrypted, signed message. People who read it contact nobody: the picture comes from other members like any attachment, and nothing is fetched while you type. Until you choose, it is off: the first link you send goes out as you typed it and the app asks once. This switch is the same choice; set it here and the question is not asked."
        checked={sendingCards(cardChoice(S.prefs))}
        onclick={() => setPref(CARD_PREF, !sendingCards(cardChoice(S.prefs)))}
      />
    {/if}
    <SettingRow
      icon="spark"
      title="Rich presence"
      exposes="On: people who can see you see what is playing"
      info="Reads what your music player is playing (over MPRIS) and shows it as your status to people who can already see you. Nothing is sent anywhere else."
      sub={richPresenceSupported
        ? "Show what you're listening to as your status"
        : "Not supported on this platform yet"}
      checked={richPresence}
      disabled={!richPresenceSupported}
      onclick={toggleRichPresence}
    />
    <SettingRow
      icon="bell"
      title="Notification shows"
      sub="What shows on your lock screen and in the notification shade"
      info="Concord can only hide what it writes. Your phone may still show that Concord sent something."
    >
      <Select
        label="Notification shows"
        value={normalizeNotifyMode(S.prefs.notifyShows)}
        onPick={(v) => setPref("notifyShows", v)}
        options={NOTIFY_MODES.map((o) => ({ value: o.id, label: o.label }))}
      />
    </SettingRow>
  </SettingsSection>

  <SettingsSection
    label="Calls"
    desc="Who learns your IP address when you are on a call."
  >
    <SettingRow
      icon="lock"
      title="Hide my IP on calls"
      sub={mediaRelay === false
        ? S.prefs.hideCallIp
          ? "On, but this rendezvous has no media relay — calls still show your IP"
          : "Would relay call media — this rendezvous has no media relay"
        : "Relay call media instead of connecting directly"}
      info="A connected rendezvous is how peers find each other. Hiding your IP from the people on a call needs a TURN media relay running on that same host, which the operator has to turn on. Without one, calls still connect, peer-to-peer. Meetings with browser guests always try to relay when one exists."
      checked={S.prefs.hideCallIp}
      onclick={() => setPref("hideCallIp", !S.prefs.hideCallIp)}
    />
    <SettingRow
      icon="lock"
      title="No third-party call servers"
      sub={S.prefs.noThirdPartyIce !== false
        ? ownStun
          ? "On — calls ask only your rendezvous"
          : "On — your rendezvous has no STUN responder, so calls between two home networks may not connect"
        : ownStun
          ? "Off, but your rendezvous answers this itself — no third party is asked"
          : "Off — starting a call asks a public server for your address"}
      info="To connect two people who are both behind home routers, each side has to learn its own public address when a call starts. If your rendezvous runs its own STUN responder, it answers that and nobody else is asked. If it does not, then with this switch on (the default) nobody is asked: calls connect directly only when one of you can be reached as you are, go through your rendezvous's relay when it has one, and otherwise do not connect. Switch it off and the app asks a public STUN server (stun.l.google.com) instead, which learns your IP and that you are starting a call — nothing else. Both people on a call need an answer, so both would have to switch it off."
      checked={S.prefs.noThirdPartyIce !== false}
      onclick={() => setPref("noThirdPartyIce", S.prefs.noThirdPartyIce === false)}
    />
    {#if ownRelay?.available}
      <SettingRow
        icon="lock"
        title="Carry my own calls through this computer"
        sub={ownRelay.on
          ? "On — a caller who can't reach you directly connects through this computer"
          : "Off — calls connect only when the two devices reach each other"}
        info="A phone on mobile data often cannot be reached directly, and cannot reach you either. With this on, a call you are in can pass through this computer instead: the phone sends its media over the connection the app already holds to this computer, and this computer hands it to your own call window. Nothing else is opened on your router and no outside server is involved. The media stays encrypted end to end; this computer forwards it without a key to read it. If the two of you have no direct connection at all, the call rides your rendezvous, held to voice and low-quality video. It only ever carries calls you are in yourself."
        checked={ownRelay.on}
        onclick={toggleOwnRelay}
      />
    {/if}
    {#if mediaRelay === false}
      <Caution
        class="ip-note"
        text="This rendezvous can't relay calls, so others on a call can still see your IP."
        detail="The switch starts working if your rendezvous gains a relay."
      />
    {/if}
  </SettingsSection>

  <SettingsSection
    label="Peeks"
    desc="What members outside a call can see of it."
  >
    <SettingRow
      icon="eye"
      title="Let others peek at my screen share"
      sub="Members outside the call can watch it, without sound. You see who is watching"
      info="A peek shows what you share to a member of the room's server who has not joined: video only, never your microphone or the call's audio, and never silently, since an eye shows on the call for everyone. Locked calls, DMs, group DMs and meetings are never peekable."
      checked={S.prefs.peekScreen !== false}
      onclick={() => {
        setPref("peekScreen", S.prefs.peekScreen === false);
        peekAllowChanged("screen", S.prefs.peekScreen !== false);
      }}
    />
    <SettingRow
      icon="eye"
      title="Let others peek at my camera"
      sub={S.prefs.peekCamera === true ? "On: members outside the call can watch it, without sound" : "Off: your camera is for the call only"}
      checked={S.prefs.peekCamera === true}
      onclick={() => {
        setPref("peekCamera", S.prefs.peekCamera !== true);
        peekAllowChanged("camera", S.prefs.peekCamera === true);
      }}
    />
    <SettingRow
      icon="speaker"
      title="Preview voice channels on hover"
      sub="Rest the pointer on a live voice channel to see who's there and what's shared"
      checked={S.prefs.peekHover !== false}
      onclick={() => setPref("peekHover", S.prefs.peekHover === false)}
    />
  </SettingsSection>

  <SettingsSection
    label="Outside services"
    desc="Each of these asks a service outside Concord on your behalf."
  >
    <SettingRow
      icon="search"
      title="Game title search"
      exposes="On: Valve sees what you type and your IP"
      sub="Suggest real games as you type, from Steam"
      info="Off by default. The collection editor's suggestions come from Valve's public storefront search, and it asks again as you type — so the title you are halfway through typing reaches Valve, along with your IP and the fact that you were online. Off, the editor still works: type a title and it is added as you wrote it. Nothing is cached and no request is made while this is off. Installs that already had a game collection when this switch arrived keep it on, because they had been using it."
      checked={S.offDevice.gameSearch}
      onclick={() => setOffDeviceSearch("gameSearch", !S.offDevice.gameSearch)}
    />
    <SettingRow
      icon="spark"
      title="Game box art"
      exposes="On: Valve sees your IP when a cover loads"
      sub="Load real cover images for game collections"
      info="Off by default. Covers come from Valve's CDN and are fetched by the app itself, so opening a profile that lists games would tell Valve your IP and the moment you were online — without you clicking anything. Off, collections show generated covers instead and nothing leaves the device."
      checked={S.prefs.gameCovers}
      onclick={() => setPref("gameCovers", !S.prefs.gameCovers)}
    />
    <SettingRow
      icon="search"
      title="GIF search"
      exposes="On: your rendezvous operator sees what you search for"
      sub="Search a GIF service through your rendezvous"
      info="On by default, because it reaches nobody new. The terms go to the rendezvous you already chose and already route your traffic through; it asks the GIF service on your behalf and sends the pictures back, so the service never sees you and your browser never connects to it. What it costs is that the rendezvous operator can see what you searched for — if that is not a trade you want with whoever runs your node, switch this off. This guild's own GIF pack still works either way: it never leaves your machine."
      checked={S.offDevice.gifSearch}
      onclick={() => setOffDeviceSearch("gifSearch", !S.offDevice.gifSearch)}
    />
  </SettingsSection>

  <SettingsSection
    label="Offline delivery"
    info="Messages that wait for you on a rendezvous while you are offline are sealed to this device. Between updated devices they use a hybrid of ML-KEM-768 and X25519, so recording them today and breaking X25519 later with a quantum computer does not open them. Devices that have not updated still use X25519 alone."
  >
    <SettingRow
      icon="lock"
      title="Require post-quantum delivery"
      sub={heldRecords.length
        ? `${heldRecords.length} held ${heldRecords.length === 1 ? "message" : "messages"} below`
        : "Hold offline messages that arrive without post-quantum protection"}
      info="Off by default. Off, a message sealed the old way is delivered as usual. On, it is held here, out of the conversation, until you let it in or discard it; held messages go after 30 days. Turn it on once everyone you talk to has updated, or a person on an old version can only reach you while you are both online."
      checked={requirePQ}
      onclick={toggleRequirePQ}
    />
    {#each heldRecords as r (r.id)}
      <div class="mbx-rec">
        <div class="mbx-text">
          <span class="mbx-who">{r.account.slice(0, 9)}</span>
          {new Date(r.at).toLocaleString()} · {r.text || "(no text)"}
        </div>
        <div class="bio-actions">
          <button class="primary" type="button" onclick={() => mailboxAct(api.releaseMailboxRecord, r.id)}>Let in</button>
          <button class="quiet" type="button" onclick={() => mailboxAct(api.discardMailboxRecord, r.id)}>Discard</button>
        </div>
      </div>
    {/each}
    {#if downgradeRecords.length}
      <Caution
        class="ip-note"
        text={`${downgradeRecords.length} ${downgradeRecords.length === 1 ? "message" : "messages"} came without post-quantum protection from a device that had it before.`}
        detail="They were delivered. The usual cause is a device that went back to an older version; a sender stripping the protection would look the same."
      />
      {#each downgradeRecords as r (r.id)}
        <div class="mbx-rec">
          <div class="mbx-text">
            <span class="mbx-who">{r.account.slice(0, 9)}</span>
            {new Date(r.at).toLocaleString()}
          </div>
          <button class="quiet" type="button" onclick={() => mailboxAct(api.discardMailboxRecord, r.id)}>Dismiss</button>
        </div>
      {/each}
    {/if}
  </SettingsSection>

  {#if webAddress.available}
  <SettingsSection label="This computer">
    <SettingRow
      icon="lock"
      title="New address every launch"
      sub={webAddress.perLaunch ? "From the next start, Concord opens at a new address each time" : "Concord keeps one private address on this computer"}
      info="Concord opens in your browser at an address only it knows, so no other program can pose as it. Kept, that address lets the browser remember Concord's settings and permissions, but it can leak: a program that takes Concord's port while Concord is not running learns it if you reload an old tab or open a bookmark of it then, so open Concord from your launcher and do not bookmark the address. A new address every launch closes that, and keeps the address from other people on a shared computer, who could read it when Concord opens the browser. The cost is the browser asking for the microphone, camera and notifications again each time. The change takes effect the next time Concord starts."
      checked={webAddress.perLaunch}
      onclick={togglePerLaunch}
    />
  </SettingsSection>
  {/if}

  <SettingsSection label="Deleted messages">
    <SettingRow
      icon="trash"
      title="Show deleted messages"
      sub="Leave a faint marker where one used to be"
      info="Off, a deleted message simply disappears. On, a faint marker stays where it was, and a moderator can reveal the original text."
      checked={S.prefs.showDeleted}
      onclick={() => setPref("showDeleted", !S.prefs.showDeleted)}
    />
  </SettingsSection>

  <SettingsSection label="People">
    <SettingRow
      icon="members"
      title="Message requests"
      info="A DM from someone you don't share a guild with, haven't verified and never messaged first waits here. Concord holds their invitation without opening it, so until you accept they can't see your profile, your presence, or that you're even there."
      sub={S.requests.length
        ? `${S.requests.length} waiting`
        : "DMs from people you don't know yet"}
      to="requests"
      from="privacy"
    />
    <SettingRow
      icon="lock"
      title="Blocked users"
      info="Blocking hides everything the person puts in front of you — their messages and forum posts, their reactions on yours, their typing line, their moments, their name in a call — and stops them adding you to a DM or a guild. Nothing is deleted and nobody is removed from anything: they stay in the guilds you share, other people still see them, and unblocking brings all of it straight back. The list lives on THIS device only. It is not synced to your other devices and it is not in your backup, so a phone you have linked has its own list to fill in."
      sub="Hidden on this device — not synced to your others"
      to="blocked"
      from="privacy"
    />
  </SettingsSection>

  {#if S.isMobile && (bio.available || bio.enrolled)}
  <SettingsSection
    label="This device"
    info="Everything here is about this one install. Concord has no account database to delete you from — your data is on the devices that hold it, and this is the one you are holding."
  >
      <SettingRow
        icon="key"
        title="Fingerprint unlock"
        sub={bio.enrolled
          ? "Your fingerprint opens Concord on this phone"
          : "Unlock with your fingerprint instead of typing your passphrase"}
        info="The key your fingerprint releases stays in this phone's secure hardware, and Concord turns it off by itself if the phone's fingerprints change. Your passphrase still unlocks Concord, and you need it on a computer and to recover."
        checked={bio.enrolled}
        disabled={bioBusy}
        onclick={toggleBio}
      />
      {#if askBioPass && !bio.enrolled}
        <form
          class="bio-pass"
          onsubmit={(e) => {
            e.preventDefault();
            enrolBio();
          }}
        >
          <label class="bio-fld">
            <span>Your passphrase, to turn it on</span>
            <!-- svelte-ignore a11y_autofocus -->
            <input type="password" bind:value={bioPass} autocomplete="current-password" autofocus />
          </label>
          <div class="bio-actions">
            <button class="primary" type="submit" disabled={!bioPass || bioBusy}>
              {bioBusy ? "Waiting for your fingerprint…" : "Continue"}
            </button>
            <button class="quiet" type="button" onclick={() => ((askBioPass = false), (bioPass = ""))}>Cancel</button>
          </div>
        </form>
      {/if}
      <SettingRow
        icon="lock"
        title="App lock"
        sub={bio.enrolled
          ? "Ask for your fingerprint once the phone's unlock is a while ago"
          : "Turn on fingerprint unlock first"}
        checked={bio.enrolled && appLockOn}
        disabled={!bio.enrolled}
        onclick={toggleAppLock}
      />
      {#if bio.enrolled && appLockOn && lockWin !== null}
        <SettingRow
          icon="clock"
          title="Stay open after the phone unlocks for"
          sub="Inside this time Concord opens with no fingerprint"
          info="Unlocking the phone opens Concord too, for this long. After it, or after the screen turns off and this time passes, Concord asks again. The phone's secure hardware keeps the time, not Concord. Every open asks each time you come back."
        >
          <div class="seg" role="radiogroup" aria-label="Lock time">
            {#each LOCK_WINDOWS as c (c.seconds)}
              <button
                type="button"
                class="seg-btn"
                class:on={lockWin === c.seconds}
                role="radio"
                aria-checked={lockWin === c.seconds}
                disabled={bioBusy}
                onclick={() => chooseLockWindow(c.seconds)}>{c.label}</button
              >
            {/each}
          </div>
        </SettingRow>
      {/if}
  </SettingsSection>
  {/if}

  <SettingsSection
    label="Danger zone"
    tone="danger"
    desc="Both erase for good and ask before they do."
    info="Everything here is about this one install. Concord has no account database to delete you from — your data is on the devices that hold it, and this is the one you are holding."
  >
    <SettingRow
      icon="trash"
      title={purging ? "Emptying…" : "Empty trash"}
      sub="Erase every deleted message's retained text"
      info="Erases the retained text for good, so 'Show original' has nothing left to reveal on this device. This can't be undone."
      danger
      disabled={purging}
      onclick={() => (confirmPurge = true)}
    />
    <SettingRow
      icon="trash"
      title="Delete everything on this device"
      sub="Erase your identity, guilds and message history from here"
      info="Wipes the keystore, the encrypted database and the MLS group state, leaving the app as it was before you first opened it. It reaches nothing outside this device: messages you have sent are on the recipients' machines and cannot be recalled. If another of your devices is still linked, re-linking this one brings your guilds and history back; the 24-word recovery phrase on its own does not — it restores the account key and, when another of your devices or someone you share a guild with is online, your profile, but no guilds or history."
      danger
      onclick={() => (confirmWipe = true)}
    />
  </SettingsSection>
</RailShell>

{#if confirmWipe}
  <ModalWipeDevice onClose={() => (confirmWipe = false)} />
{/if}

{#if confirmPurge}
  <ConfirmDialog
    title="Empty deleted-message trash?"
    body="Every deleted message's retained text is permanently erased on this device. This can't be undone, and 'Show original' will have nothing left to reveal."
    confirmLabel="Empty trash"
    onConfirm={emptyTrash}
    onClose={() => (confirmPurge = false)}
  />
{/if}

<style>
  .seg {
    display: flex;
    flex-wrap: wrap;
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    overflow: hidden;
  }
  .seg-btn {
    flex: 1;
    padding: var(--sp-2) var(--sp-2);
    border: none;
    background: var(--bg-2);
    color: var(--text-muted);
    font-size: var(--fs-compact);
    white-space: nowrap;
  }
  .seg-btn.on {
    background: var(--accent-soft);
    color: var(--text);
  }
  .bio-pass {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: 0 0 var(--sp-3) var(--sp-5);
  }
  .bio-fld {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
  }
  .bio-fld span {
    font-size: var(--fs-tiny);
    color: var(--text-muted);
  }
  .bio-actions {
    display: flex;
    gap: var(--sp-2);
  }
  /* Full-strength, not a faded disabled row: locking a privacy switch without
     saying why is how this read as broken. Sits in the group's card under
     Hide my IP so the reason is on the setting, not in an ⓘ. */
  .mbx-rec {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-2);
    padding: 0 0 var(--sp-2) var(--sp-5);
  }
  .mbx-text {
    min-width: 0;
    overflow-wrap: anywhere;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .mbx-who {
    font-family: var(--font-mono, monospace);
    color: var(--text);
    margin-right: var(--sp-1);
  }
  :global(.warn-line.ip-note) {
    padding: 0 0 var(--sp-2) var(--sp-5);
  }
</style>
