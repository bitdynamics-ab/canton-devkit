import { Fragment, useEffect, useMemo, useRef, useState } from "react";
import {
  ApiError,
  acceptTransfer,
  aliasMapFrom,
  allocateToken,
  burnToken,
  cancelAllocation,
  createParty,
  createToken,
  faucetToken,
  fetchAllocations,
  fetchPendingTransfers,
  launchDemoToken,
  fetchTokenIdentity,
  fetchActivity,
  fetchHoldingContracts,
  fetchParties,
  removeParty,
  fetchHoldings,
  fetchInstruments,
  fetchInstrumentSummary,
  fetchMatrix,
  mintToken,
  planTransfer,
  transferToken,
  withdrawAllocation,
  type ActivityEvent,
  type AliasMap,
  type AllocationSummary,
  type TransferSummary,
  type BalanceMatrix,
  type HoldingSource,
  type HolderRow,
  type TokenHolding,
  type PartyRef,
  type HoldingContract,
  type InstrumentRef,
  type InstrumentSummary,
  type Role,
  type TokenRef,
} from "../api";
import { useInstanceSelection } from "../shell/useInstanceSelection";
import { useIdentityRole } from "../shell/useIdentityRole";
import { choose, useParticipants } from "../shell/useParticipants";
import { W, wMono, tableCaps, wideCaps, tint, R, FAST, fs, participantColor } from "../tokens";
import { Button } from "../components/Button";
import { MonoId } from "../components/MonoId";
import { CopyPartyId } from "../components/CopyPartyId";
import {
  Dot,
  IcArrowRight,
  IcArrowUp,
  IcBolt,
  IcCheck,
  IcChevronDown,
  IcChevronRight,
  IcDroplet,
  IcFlame,
  IcPlus,
  IcX,
} from "../components/icons";

// Activity feed page size; "Load more" grows the limit by this step.
const ACTIVITY_PAGE = 50;

function shortParty(p: string): string {
  const i = p.indexOf("::");
  return i > 0 ? p.slice(0, i) : p;
}

// Prefers a registered alias over the `::`-prefix fallback.
function partyLabel(aliases: AliasMap, p: string): string {
  return aliases[p] ?? shortParty(p);
}

// Capability guard keyed on the machine generation tag, not the display
// label: mint requires a native V2 (CIP-0112) instrument created on-ledger.
export function mintDisabledReason(t: InstrumentRef): string | null {
  if (t.generation !== "v2")
    return `${t.symbol} (${t.standard}) has no standard mint. Use the asset's wallet UI.`;
  if (!t.on_ledger)
    return `${t.symbol} is recorded only. Create it on-ledger first.`;
  return null;
}
const BURN_DISABLED_REASON =
  "Burn is only available on a native CIP-0112 v2 token created on this " +
  "instance. Amulet has no burn surface.";

// Remediation for the on-ledger create 412 (TEST_TOKEN_DAR_UNAVAILABLE).
const TOKEN_DAR_UNAVAILABLE_HINT =
  "The test-token DAR isn't published for this instance's Splice version, so on-ledger " +
  "V2 tokens can't be created here. Bring up Splice 0.6.11 or newer " +
  "(localnet up --version 0.6.12) and re-run.";

export function createErrorText(e: unknown): string {
  if (e instanceof ApiError && e.code === "TEST_TOKEN_DAR_UNAVAILABLE") {
    return TOKEN_DAR_UNAVAILABLE_HINT;
  }
  return e instanceof ApiError ? e.message : "create failed";
}

// Collapse the two-column instrument/detail layout to a single column on
// narrow viewports (phones, tablets, split panes). Breakpoint accounts for
// the ~285px non-collapsing sidebar: below ~1024px the fixed 320px list +
// detail can't sit side by side without squeezing the detail to nothing, so
// they stack instead of forcing horizontal scroll. matchMedia is mocked in
// the test setup.
function useIsNarrow(maxWidth = 1024): boolean {
  const query = `(max-width: ${maxWidth}px)`;
  const [narrow, setNarrow] = useState(
    typeof window !== "undefined" && typeof window.matchMedia === "function"
      ? window.matchMedia(query).matches
      : false,
  );
  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") return;
    const mq = window.matchMedia(query);
    const sync = () => setNarrow(mq.matches);
    sync();
    mq.addEventListener("change", sync);
    return () => mq.removeEventListener("change", sync);
  }, [query]);
  return narrow;
}

// Holder rows synthesized from the holdings payload, for the offline path:
// the live instrument summary (an ACS scan) is unreachable but the registry
// pseudo-balances are. Lets the Holders table render (with HoldersCard's
// "registry pseudo-balances" disclaimer) instead of hanging on "Loading
// holders…". pct is share-of-total; registry balances aren't on-ledger
// UTXOs, so contract_count is 0.
function summaryFromHoldings(holdings: TokenHolding[] | null): InstrumentSummary | null {
  if (!holdings) return null;
  const total = holdings.reduce((sum, h) => sum + (Number(h.amount) || 0), 0);
  const holders: HolderRow[] = holdings.map((h) => ({
    party: h.party,
    balance: h.amount,
    contract_count: 0,
    pct_of_supply: total > 0 ? (((Number(h.amount) || 0) / total) * 100).toFixed(1) : "0",
  }));
  return {
    instrument_id: "",
    admin: "",
    total_supply: String(total),
    holder_count: holders.length,
    contract_count: 0,
    holders,
  };
}

export function TokensScreen() {
  const sel = useInstanceSelection();
  const instance = sel.selected;
  // Top-level act-as identity, threaded through every token API call so
  // the whole screen reads/writes as this role; persisted per instance.
  const [storedRole, setRole] = useIdentityRole(instance ?? "");
  const participants = useParticipants(instance);
  const [identityRoles, setIdentityRoles] = useState<readonly Role[] | null>(null);
  const availableRoles = identityRoles ?? participants.names;
  const role = choose({ names: availableRoles, defaultParticipant: participants.defaultParticipant }, storedRole);

  const [list, setList] = useState<InstrumentRef[]>([]);
  const [listErr, setListErr] = useState<string | null>(null);
  const [refreshTick, setRefreshTick] = useState(0);
  const [activeSymbol, setActiveSymbol] = useState<string | null>(null);
  const [view, setView] = useState<"instruments" | "matrix">("instruments");

  const [holdingsErr, setHoldingsErr] = useState<string | null>(null);
  // "registry" (vs "ledger") drives the pseudo-balance disclaimer banner and
  // the Holders footer label. The live summary (an ACS scan) is the primary
  // source of holder balances; `holdings` is the fallback the Holders table
  // renders when that scan is unreachable but the registry pseudo-balances
  // are (an offline instance) — otherwise the table hangs on "Loading holders…".
  const [holdingsSource, setHoldingsSource] = useState<HoldingSource>("ledger");
  const [holdings, setHoldings] = useState<TokenHolding[] | null>(null);
  const [expanded, setExpanded] = useState<string | null>(null);
  const [contracts, setContracts] = useState<HoldingContract[]>([]);
  const expandSeqRef = useRef(0);
  const [matrix, setMatrix] = useState<BalanceMatrix | null>(null);
  const [matrixErr, setMatrixErr] = useState<string | null>(null);
  // Which token the Holdings matrix is filtered to (null = full grid).
  const [matrixSymbol, setMatrixSymbol] = useState<string | null>(null);
  const [summary, setSummary] = useState<InstrumentSummary | null>(null);
  // Wall-clock of the last successful balance scan, for the Holders footer.
  const [scannedAt, setScannedAt] = useState("");
  const [parties, setParties] = useState<PartyRef[]>([]);
  const [showParties, setShowParties] = useState(false);
  const aliases: AliasMap = useMemo(() => aliasMapFrom(parties), [parties]);
  const isNarrow = useIsNarrow();
  // Prefer the live summary; fall back to registry pseudo-balances so the
  // Holders table renders on an offline instance instead of hanging.
  const holdersView = useMemo(
    () => summary ?? summaryFromHoldings(holdings),
    [summary, holdings],
  );
  const [detailTab, setDetailTab] = useState<"overview" | "activity" | "offers" | "allocations">("overview");
  const [activity, setActivity] = useState<ActivityEvent[] | null>(null);
  const [activityErr, setActivityErr] = useState<string | null>(null);
  // Requested page size; "Load more" grows it. activityTruncated is set
  // when the ledger scan itself was capped (distinct from a full page).
  const [activityLimit, setActivityLimit] = useState(ACTIVITY_PAGE);
  const [activityTruncated, setActivityTruncated] = useState(false);
  const [allocations, setAllocations] = useState<AllocationSummary[] | null>(null);
  const [allocationsErr, setAllocationsErr] = useState<string | null>(null);
  // Pending transfer offers are fetched eagerly (not gated on the tab) so
  // the "N" badge is visible without opening it — the whole point is that
  // offers stop being undiscoverable. offers === null means "not loaded".
  const [offers, setOffers] = useState<TransferSummary[] | null>(null);
  const [offersErr, setOffersErr] = useState<string | null>(null);
  const [offersTruncated, setOffersTruncated] = useState(false);
  // Instruction ids whose accept is in flight — the row's button is
  // disabled while present so a double-click can't submit the accept twice.
  const [acceptingIds, setAcceptingIds] = useState<Set<string>>(new Set());

  const [showCreate, setShowCreate] = useState(false);
  const [modal, setModal] = useState<
    | { kind: "mint"; symbol: string; amount?: string }
    | { kind: "transfer"; symbol: string }
    | { kind: "burn"; symbol: string }
    | { kind: "faucet"; symbol: string }
    | { kind: "accept"; id?: string; party?: string }
    | { kind: "allocate"; symbol: string }
    | null
  >(null);
  const [topNotice, setTopNotice] = useState<{ tone: "ok" | "warn" | "err"; text: string } | null>(null);
  const [demoBusy, setDemoBusy] = useState(false);

  useEffect(() => {
    if (!instance) {
      setList([]);
      setActiveSymbol(null);
      return;
    }
    let cancelled = false;
    fetchInstruments(instance, role)
      .then((items) => {
        if (cancelled) return;
        setList(items);
        setListErr(null);
        const syms = items.map((t) => t.symbol ?? t.instrument_id);
        if (syms.length > 0 && (!activeSymbol || !syms.includes(activeSymbol))) {
          setActiveSymbol(syms[0]);
        }
      })
      .catch((e: unknown) => {
        if (cancelled) return;
        setListErr(e instanceof ApiError ? e.message : "failed to load tokens");
      });
    return () => {
      cancelled = true;
    };
    // activeSymbol intentionally NOT in deps — selecting a row shouldn't refetch the list.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [instance, role, refreshTick]);

  // Available identities from the backend. Best-effort: on failure the
  // switcher keeps the static default. Only re-runs per instance.
  useEffect(() => {
    if (!instance) return;
    let cancelled = false;
    fetchTokenIdentity(instance)
      .then((id) => {
        if (!cancelled && id.available_roles?.length) {
          setIdentityRoles(id.available_roles);
        }
      })
      .catch(() => {
        if (!cancelled) setIdentityRoles(null);
      });
    return () => {
      cancelled = true;
    };
  }, [instance]);

  useEffect(() => {
    if (!instance || view !== "matrix") return;
    let cancelled = false;
    fetchMatrix(instance, role)
      .then((m) => {
        if (!cancelled) {
          setMatrix(m);
          setMatrixErr(null);
        }
      })
      .catch((e: unknown) => {
        if (!cancelled) setMatrixErr(e instanceof ApiError ? e.message : "failed to load matrix");
      });
    return () => {
      cancelled = true;
    };
  }, [instance, view, role, refreshTick]);

  // Opening the matrix focuses the instrument selected on the Instruments
  // tab, so "pick a token → matrix follows" holds across the two views.
  // The All chip clears it back to the full grid.
  useEffect(() => {
    if (view === "matrix") setMatrixSymbol(activeSymbol);
  }, [view, activeSymbol]);

  useEffect(() => {
    if (!instance || !activeSymbol) {
      return;
    }
    let cancelled = false;
    setExpanded(null);
    setContracts([]);
    setHoldings(null);
    fetchHoldings(instance, activeSymbol, undefined, role)
      .then((r) => {
        if (!cancelled) {
          setHoldings(r.holdings);
          setHoldingsSource(r.source ?? "ledger");
          setHoldingsErr(null);
        }
      })
      .catch((e: unknown) => {
        if (!cancelled) {
          setHoldingsErr(e instanceof ApiError ? e.message : "failed to load holdings");
        }
      });
    return () => {
      cancelled = true;
    };
  }, [instance, activeSymbol, role, refreshTick]);

  useEffect(() => {
    if (!instance) {
      setParties([]);
      return;
    }
    let cancelled = false;
    fetchParties(instance, role)
      .then((p) => {
        if (!cancelled) setParties(p);
      })
      .catch(() => {
        if (!cancelled) setParties([]);
      });
    return () => {
      cancelled = true;
    };
  }, [instance, role, refreshTick]);

  // Best-effort: a failure just hides the KPI strip; holdings still load.
  useEffect(() => {
    if (!instance || !activeSymbol) {
      setSummary(null);
      return;
    }
    let cancelled = false;
    fetchInstrumentSummary(instance, activeSymbol, role)
      .then((s) => {
        if (cancelled) return;
        setSummary(s);
        setScannedAt(new Date().toLocaleTimeString("en-GB", { hour12: false }));
      })
      .catch(() => {
        if (!cancelled) setSummary(null);
      });
    return () => {
      cancelled = true;
    };
  }, [instance, activeSymbol, role, refreshTick]);

  // Lazy: only when the Activity tab is open (a full historical scan,
  // heavier than the ACS-snapshot lenses). Re-runs when activityLimit grows.
  useEffect(() => {
    if (!instance || !activeSymbol || detailTab !== "activity") return;
    let cancelled = false;
    setActivity(null);
    setActivityErr(null);
    fetchActivity(instance, activeSymbol, role, activityLimit)
      .then((page) => {
        if (!cancelled) {
          setActivity(page.events);
          setActivityTruncated(page.truncated);
        }
      })
      .catch((e: unknown) => {
        if (!cancelled) setActivityErr(e instanceof ApiError ? e.message : "failed to load activity");
      });
    return () => {
      cancelled = true;
    };
  }, [instance, activeSymbol, detailTab, role, refreshTick, activityLimit]);

  // Reset the activity page size whenever the instrument or role changes,
  // so a deep "Load more" on one instrument doesn't carry into the next.
  useEffect(() => {
    setActivityLimit(ACTIVITY_PAGE);
    setActivityTruncated(false);
  }, [activeSymbol, role, instance]);

  // Lazy: only when the Allocations tab is open. Not instrument-scoped —
  // shows every visible allocation regardless of the active symbol.
  useEffect(() => {
    if (!instance || detailTab !== "allocations") return;
    let cancelled = false;
    setAllocations(null);
    setAllocationsErr(null);
    fetchAllocations(instance, undefined, role)
      .then((r) => {
        if (!cancelled) setAllocations(r.allocations);
      })
      .catch((e: unknown) => {
        if (!cancelled) setAllocationsErr(e instanceof ApiError ? e.message : "failed to load allocations");
      });
    return () => {
      cancelled = true;
    };
  }, [instance, detailTab, role, refreshTick]);

  // Eager (not tab-gated) so the Offers tab can show a live "N" badge. A
  // scan failure (e.g. no live endpoint) leaves the badge off and surfaces
  // only inside the panel, so an offline instance doesn't nag.
  useEffect(() => {
    if (!instance) {
      setOffers(null);
      setOffersErr(null);
      setOffersTruncated(false);
      return;
    }
    let cancelled = false;
    fetchPendingTransfers(instance, undefined, role)
      .then((r) => {
        if (cancelled) return;
        setOffers(r.transfers);
        setOffersTruncated(r.truncated);
        setOffersErr(null);
      })
      .catch((e: unknown) => {
        if (cancelled) return;
        // Keep offers null (not []) on error so the panel shows only the
        // error, not a contradictory "No pending offers" empty state.
        setOffers(null);
        setOffersTruncated(false);
        setOffersErr(e instanceof ApiError ? e.message : "failed to load offers");
      });
    return () => {
      cancelled = true;
    };
  }, [instance, role, refreshTick]);

  // Selecting a different instrument resets the detail tab to Overview.
  useEffect(() => {
    setDetailTab("overview");
  }, [activeSymbol]);

  const active = useMemo(
    () => list.find((t) => (t.symbol ?? t.instrument_id) === activeSymbol) ?? null,
    [list, activeSymbol],
  );

  // Each click bumps expandSeq; the in-flight closure bails when its seq
  // no longer matches, so a stale fetch can't overwrite a newer click.
  function toggleExpand(party: string) {
    if (expanded === party) {
      setExpanded(null);
      setContracts([]);
      return;
    }
    if (!instance || !activeSymbol) return;
    const seq = expandSeqRef.current + 1;
    expandSeqRef.current = seq;
    setExpanded(party);
    setContracts([]);
    fetchHoldingContracts(instance, activeSymbol, party, role)
      .then((cs) => {
        if (expandSeqRef.current === seq) setContracts(cs ?? []);
      })
      .catch(() => {
        if (expandSeqRef.current === seq) setContracts([]);
      });
  }

  function bump() {
    setRefreshTick((n) => n + 1);
  }

  function renderActionError(e: unknown, fallback: string): { tone: "warn" | "err"; text: string } {
    if (e instanceof ApiError && e.code === "NEEDS_V2_LOCALNET") {
      return {
        tone: "warn",
        text:
          "This action needs a running Splice 0.6.11 or newer LocalNet " +
          "(localnet up --version 0.6.12).",
      };
    }
    if (e instanceof ApiError && e.code === "TEST_TOKEN_DAR_UNAVAILABLE") {
      return { tone: "warn", text: TOKEN_DAR_UNAVAILABLE_HINT };
    }
    return { tone: "err", text: e instanceof ApiError ? e.message : fallback };
  }

  // Runs a per-allocation action promise (settle/withdraw/cancel), surfaces
  // a notice on success/failure, and refreshes the allocations list.
  async function runAllocationAction(p: Promise<void>, verb: string) {
    try {
      await p;
      setTopNotice({ tone: "ok", text: `Allocation ${verb} submitted.` });
    } catch (e) {
      setTopNotice(renderActionError(e, `${verb} failed`));
    } finally {
      bump();
    }
  }

  // Accepts a pending offer straight from its row — the id + receiver come
  // from the listed instruction, so no manual entry. bump() refreshes the
  // offers list, holdings, and summary once it settles.
  async function runAcceptAction(id: string, receiver: string) {
    if (!instance || acceptingIds.has(id)) return;
    setAcceptingIds((s) => new Set(s).add(id));
    try {
      await acceptTransfer(instance, id, receiver || undefined, role);
      // Drop the accepted offer immediately so the row and badge don't
      // linger accept-enabled in the window before the refetch lands.
      setOffers((prev) => (prev ? prev.filter((o) => o.contract_id !== id) : prev));
      setTopNotice({ tone: "ok", text: "Transfer accepted." });
    } catch (e) {
      setTopNotice(renderActionError(e, "accept failed"));
    } finally {
      setAcceptingIds((s) => {
        const n = new Set(s);
        n.delete(id);
        return n;
      });
      bump();
    }
  }

  // Server composes issuer-party → create → mint → faucet-a-holder.
  async function launchDemo() {
    if (!instance) return;
    setDemoBusy(true);
    setTopNotice(null);
    try {
      const res = await launchDemoToken(instance, undefined, role);
      setActiveSymbol(res.token.symbol);
      bump();
      setTopNotice({
        tone: "ok",
        text: res.seeded
          ? `Launched ${res.token.symbol}. Supply minted to ${res.issuer.alias}, ${res.holder?.alias ?? "a holder"} funded. Try a transfer.`
          : `Launched ${res.token.symbol}. Supply minted to ${res.issuer.alias}.`,
      });
    } catch (e) {
      setTopNotice(renderActionError(e, "demo launch failed"));
    } finally {
      setDemoBusy(false);
    }
  }

  if (!instance) {
    return (
      <section style={{ padding: 24 }}>
        <Header />
        <p style={{ color: W.dim }}>Select an instance from the topbar to view its tokens.</p>
      </section>
    );
  }
  if (listErr) {
    return (
      <section style={{ padding: 24 }}>
        <Header right={<RoleSwitcher role={role} roles={availableRoles} onChange={setRole} />} />
        <p role="alert" style={{ color: W.err }}>{listErr}</p>
      </section>
    );
  }

  return (
    <section style={{ padding: 24, display: "flex", flexDirection: "column", gap: 14 }}>
      <Header
        subtitle={
          <>
            {list.length} {list.length === 1 ? "instrument" : "instruments"} on{" "}
            <code style={{ fontFamily: wMono }}>{instance}</code> · {parties.length}{" "}
            {parties.length === 1 ? "party" : "parties"} · Token Standard V2
          </>
        }
        right={
          <span style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap", justifyContent: "flex-end" }}>
            <RoleSwitcher role={role} roles={availableRoles} onChange={setRole} />
            <Button variant="ghost" size="sm" onClick={() => setShowParties(true)}>
              Parties{parties.length > 0 ? ` (${parties.length})` : ""}
            </Button>
            <Button
              variant="ghost"
              size="sm"
              icon={<IcBolt />}
              disabled={demoBusy}
              onClick={() => void launchDemo()}
              title="Provision a live, transferable demo token in one click"
            >
              {demoBusy ? "Launching…" : "Launch demo"}
            </Button>
            <Button
              variant="primary"
              size="sm"
              icon={<IcPlus />}
              onClick={() => setShowCreate(true)}
            >
              New instrument
            </Button>
          </span>
        }
      />

      {topNotice && (
        <div role="status" style={notice(topNotice.tone)}>{topNotice.text}</div>
      )}

      <div style={{ display: "flex", gap: 4, background: W.surface2, borderRadius: 4, padding: 3, width: "fit-content", border: `1px solid ${W.border}` }}>
        {(["instruments", "matrix"] as const).map((v) => (
          <button
            key={v}
            onClick={() => setView(v)}
            style={{
              padding: "5px 14px", fontSize: fs.meta, borderRadius: 2, border: "none", cursor: "pointer",
              fontWeight: 600,
              background: view === v ? W.brand : "transparent",
              color: view === v ? W.onAccent : W.dim,
            }}
          >
            {v === "instruments" ? "Instruments" : "Holdings matrix"}
          </button>
        ))}
      </div>

      {view === "matrix" ? (
        <MatrixLens matrix={matrix} err={matrixErr} aliases={aliases} filter={matrixSymbol} onFilter={setMatrixSymbol} />
      ) : list.length === 0 ? (
        <div style={{ background: W.surface, border: `1px solid ${W.border}`, borderRadius: 4, padding: 24, textAlign: "center" }}>
          <div style={{ color: W.text, fontSize: fs.lead, fontWeight: 600, marginBottom: 4 }}>
            No tokens on <code>{instance}</code> yet
          </div>
          <div style={{ color: W.dim, fontSize: fs.body, marginBottom: 16 }}>
            Go from empty to a live, transferable token in one click. No party ids to paste.
          </div>
          <div style={{ display: "flex", gap: 10, justifyContent: "center", flexWrap: "wrap" }}>
            <Button variant="primary" size="md" icon={<IcBolt />} disabled={demoBusy} onClick={() => void launchDemo()}>
              {demoBusy ? "Launching demo…" : "Launch demo token"}
            </Button>
            <Button variant="secondary" size="md" icon={<IcPlus />} onClick={() => setShowCreate(true)}>
              Create token manually
            </Button>
          </div>
          <div style={{ color: W.faint, fontSize: fs.label, marginTop: 14 }}>
            One click provisions an issuer party, a DEMO instrument with supply, and a funded holder.
            Or run <code>dpm localnet token demo --instance {instance}</code>.
          </div>
        </div>
      ) : (
        <div style={{ display: "grid", gridTemplateColumns: isNarrow ? "minmax(0, 1fr)" : "320px minmax(0, 1fr)", gap: 14 }}>
          <div style={{ background: W.surface, border: `1px solid ${W.border}`, borderRadius: R.card, overflow: "hidden", alignSelf: "start" }}>
            <div style={{ ...tableCaps, fontSize: fs.label, color: W.dim, padding: "9px 14px", background: W.surface2, borderBottom: `1px solid ${W.border}` }}>
              On this instance
            </div>
            {list.map((t) => {
              const sym = t.symbol ?? t.instrument_id;
              const isActive = sym === activeSymbol;
              return (
                <button
                  key={sym}
                  onClick={() => setActiveSymbol(sym)}
                  style={{
                    display: "block", width: "100%", textAlign: "left", padding: "10px 14px",
                    background: isActive ? W.selRow : "transparent",
                    borderLeft: `2px solid ${isActive ? W.brand : "transparent"}`,
                    borderTop: "none", borderRight: "none", borderBottom: `1px solid ${W.border}`,
                    cursor: "pointer",
                    transition: `background-color ${FAST}`,
                  }}
                >
                  <div style={{ fontWeight: 600, fontSize: fs.data, color: W.text }}>
                    {sym} {t.name && <span style={{ color: W.dim, fontWeight: 400 }}>· {t.name}</span>}
                  </div>
                  <div style={{ color: W.dim, fontSize: fs.label, marginTop: 2 }}>
                    {t.standard}{t.on_ledger ? " · on-ledger" : " · recorded"}
                  </div>
                </button>
              );
            })}
            <div style={{ padding: "10px 14px", background: W.sunken, borderTop: `1px solid ${W.border}`, fontFamily: wMono, fontSize: fs.label, color: W.faint }}>
              dpm localnet token list
            </div>
          </div>

          <div style={{ background: W.surface, border: `1px solid ${W.border}`, borderRadius: 4, padding: 16 }}>
            {active && (() => {
              const sym = active.symbol ?? active.instrument_id;
              const mintReason = mintDisabledReason(active);
              return (
              <>
                <div style={{ display: "flex", alignItems: "center", gap: 10, flexWrap: "wrap" }}>
                  <h3 style={{ color: W.text, margin: 0 }}>{active.name ?? sym}</h3>
                  <span style={{ color: W.dim, fontFamily: wMono, fontSize: fs.meta }}>
                    {sym} · {active.standard}
                  </span>
                  <span style={{ marginLeft: "auto", display: "flex", alignItems: "center", gap: 6, flexWrap: "wrap", justifyContent: "flex-end" }}>
                    <Button variant="primary" size="sm" icon={<IcArrowRight />} onClick={() => setModal({ kind: "transfer", symbol: sym })}>Transfer</Button>
                    <Button
                      variant="secondary"
                      size="sm"
                      icon={<IcArrowUp />}
                      onClick={() => setModal({ kind: "mint", symbol: sym })}
                      disabled={!!mintReason}
                      title={mintReason ?? "Mint new supply"}
                    >Mint</Button>
                    <Button variant="secondary" size="sm" icon={<IcDroplet />} onClick={() => setModal({ kind: "faucet", symbol: sym })} title="Fund a party from a funded source (auto-accepted)">Faucet</Button>
                    <Button variant="secondary" size="sm" icon={<IcCheck />} onClick={() => setDetailTab("offers")} title="See pending transfer offers you can accept">Accept</Button>
                    {/* Destructive action set apart, last, behind a divider. */}
                    <span aria-hidden style={{ width: 1, height: 20, background: W.border, margin: "0 2px" }} />
                    <Button
                      variant="danger"
                      size="sm"
                      icon={<IcFlame />}
                      onClick={() => setModal({ kind: "burn", symbol: sym })}
                      disabled={!!mintReason}
                      title={mintReason ? BURN_DISABLED_REASON : "Burn holdings (archive path)"}
                    >Burn</Button>
                  </span>
                </div>
                <div style={{ display: "flex", alignItems: "center", gap: 6, color: W.dim, fontSize: fs.meta, marginTop: 4, fontFamily: wMono }}>
                  <span>admin {partyLabel(aliases, active.admin)}</span>
                  <span>· id</span>
                  <MonoId value={active.instrument_id} size={12} color={W.dim} />
                </div>

                <div style={{ display: "flex", gap: 4, margin: "16px 0 2px", borderBottom: `1px solid ${W.border}` }}>
                  {(["overview", "activity", "offers", "allocations"] as const).map((tab) => (
                    <button
                      key={tab}
                      onClick={() => setDetailTab(tab)}
                      style={{
                        display: "inline-flex",
                        alignItems: "center",
                        gap: 6,
                        background: "transparent",
                        border: "none",
                        borderBottom: `2px solid ${detailTab === tab ? W.brand : "transparent"}`,
                        color: detailTab === tab ? W.text : W.dim,
                        padding: "6px 12px",
                        fontSize: fs.data,
                        fontWeight: detailTab === tab ? 600 : 400,
                        cursor: "pointer",
                        textTransform: "capitalize",
                      }}
                    >
                      {tab}
                      {tab === "offers" && offers && offers.length > 0 && (
                        <span
                          title={`${offers.length} pending transfer offer${offers.length === 1 ? "" : "s"}`}
                          style={{
                            display: "inline-flex",
                            alignItems: "center",
                            minWidth: 16,
                            height: 16,
                            justifyContent: "center",
                            padding: "0 5px",
                            borderRadius: R.control,
                            border: `1px solid ${tint(W.brand, 34)}`,
                            background: tint(W.brand, 13),
                            color: W.brand,
                            fontSize: fs.micro,
                            fontWeight: 600,
                          }}
                        >
                          {offers.length}
                        </span>
                      )}
                    </button>
                  ))}
                </div>

                {detailTab === "overview" && (
                  <>
                    {summary && <KpiRow s={summary} narrow={isNarrow} />}
                    {summary && remainingToMint(summary) && (
                      <div style={{ display: "flex", alignItems: "center", gap: 10, margin: "10px 0 2px", flexWrap: "wrap" }}>
                        <Button
                          variant="secondary"
                          size="sm"
                          icon={<IcArrowUp />}
                          disabled={!!mintDisabledReason(active)}
                          title={mintDisabledReason(active) ?? "Mint the declared supply that hasn't been issued yet"}
                          onClick={() => setModal({ kind: "mint", symbol: sym, amount: remainingToMint(summary) })}
                        >
                          Mint {statAmount(remainingToMint(summary))} remaining
                        </Button>
                        <span style={{ color: W.dim, fontSize: fs.meta }}>
                          creating an instrument records its supply; minting is what issues it
                        </span>
                      </div>
                    )}
                    {holdersView ? (
                      <HoldersCard
                        s={holdersView}
                        aliases={aliases}
                        adminParty={active.admin}
                        expanded={expanded}
                        contracts={contracts}
                        onToggle={toggleExpand}
                        source={holdingsSource}
                        sym={sym}
                        scannedAt={scannedAt}
                        instance={instance}
                      />
                    ) : holdingsErr ? (
                      <div role="alert" style={{ color: W.err, fontSize: fs.meta, marginTop: 12 }}>{holdingsErr}</div>
                    ) : (
                      <div style={{ color: W.dim, fontSize: fs.meta, marginTop: 12 }}>Loading holders…</div>
                    )}
                  </>
                )}

                {detailTab === "activity" && (
                  <ActivityFeed
                    events={activity}
                    err={activityErr}
                    aliases={aliases}
                    limit={activityLimit}
                    truncated={activityTruncated}
                    onLoadMore={() => setActivityLimit((n) => n + ACTIVITY_PAGE)}
                  />
                )}

                {detailTab === "offers" && (
                  <PendingOffersPanel
                    offers={offers}
                    err={offersErr}
                    truncated={offersTruncated}
                    aliases={aliases}
                    accepting={acceptingIds}
                    onAccept={(id, receiver) => runAcceptAction(id, receiver)}
                    onAcceptById={() => setModal({ kind: "accept" })}
                  />
                )}

                {detailTab === "allocations" && (
                  <AllocationsPanel
                    allocations={allocations}
                    err={allocationsErr}
                    aliases={aliases}
                    onAllocate={() => setModal({ kind: "allocate", symbol: sym })}
                    onWithdraw={(id) => runAllocationAction(withdrawAllocation(instance, id, undefined, role), "withdraw")}
                    onCancel={(id) => runAllocationAction(cancelAllocation(instance, id, undefined, role), "cancel")}
                  />
                )}
              </>
              );
            })()}
          </div>
        </div>
      )}

      {showParties && (
        <PartyManagerModal
          instance={instance}
          role={role}
          synchronizers={participants.participants.find((p) => p.name === role)?.synchronizers ?? []}
          parties={parties}
          onClose={() => setShowParties(false)}
          onChanged={() => bump()}
          onError={(e) => setTopNotice(renderActionError(e, "party action failed"))}
        />
      )}
      {showCreate && (
        <CreateTokenModal
          instance={instance}
          role={role}
          parties={parties}
          onPartiesChanged={() => bump()}
          onClose={() => setShowCreate(false)}
          onCreated={(ref) => {
            setShowCreate(false);
            setActiveSymbol(ref.symbol);
            bump();
            setTopNotice({ tone: "ok", text: `Recorded ${ref.symbol} (${ref.name}).` });
          }}
        />
      )}
      {modal?.kind === "mint" && active && (
        <ActionModal
          title={`Mint ${modal.symbol}`}
          fields={[{ label: "To party", key: "to", party: true }, { label: "Amount", key: "amount" }]}
          instance={instance}
          role={role}
          parties={parties}
          initial={modal.amount ? { amount: modal.amount } : undefined}
          onPartiesChanged={() => bump()}
          onClose={() => setModal(null)}
          submit={(v) => mintToken(instance, modal.symbol, v.to, v.amount, role)}
          onDone={() => { setModal(null); bump(); }}
          onError={(e) => setTopNotice(renderActionError(e, "mint failed"))}
        />
      )}
      {modal?.kind === "transfer" && active && (
        <TransferModal
          instance={instance}
          symbol={modal.symbol}
          role={role}
          parties={parties}
          onPartiesChanged={() => bump()}
          onClose={() => setModal(null)}
          onDone={(offered) => {
            bump();
            if (offered) {
              // Hand the id to a prefilled Accept modal so the receiver settles it.
              setTopNotice({ tone: "ok", text: `Transfer offered. Accept instruction ${offered.instructionId.slice(0, 12)}… to settle it.` });
              setModal({ kind: "accept", id: offered.instructionId, party: offered.receiver });
            } else {
              setModal(null);
            }
          }}
          onError={(e) => setTopNotice(renderActionError(e, "transfer failed"))}
        />
      )}
      {modal?.kind === "burn" && active && (
        <ActionModal
          title={`Burn ${modal.symbol}`}
          fields={[{ label: "From party", key: "from", party: true }, { label: "Amount", key: "amount" }]}
          instance={instance}
          role={role}
          parties={parties}
          onPartiesChanged={() => bump()}
          onClose={() => setModal(null)}
          submit={(v) => burnToken(instance, modal.symbol, v.from, v.amount, role)}
          onDone={() => { setModal(null); bump(); }}
          onError={(e) => setTopNotice(renderActionError(e, "burn failed"))}
        />
      )}
      {modal?.kind === "faucet" && active && (
        <ActionModal
          title={`Faucet ${modal.symbol}`}
          fields={[
            { label: "To party", key: "to", party: true },
            { label: "Amount", key: "amount" },
            { label: "Source (optional, defaults to funded party)", key: "source", optional: true, party: true },
          ]}
          instance={instance}
          role={role}
          parties={parties}
          onPartiesChanged={() => bump()}
          onClose={() => setModal(null)}
          submit={(v) => faucetToken(instance, modal.symbol, v.to, v.amount, v.source || undefined, role)}
          onDone={() => { setModal(null); bump(); }}
          onError={(e) => setTopNotice(renderActionError(e, "faucet failed"))}
        />
      )}
      {modal?.kind === "accept" && (
        <ActionModal
          title="Accept transfer"
          initial={{ id: modal.id ?? "", party: modal.party ?? "" }}
          fields={[
            { label: "Transfer instruction id", key: "id" },
            { label: "Receiver party", key: "party", party: true },
          ]}
          instance={instance}
          role={role}
          parties={parties}
          onClose={() => setModal(null)}
          submit={(v) => acceptTransfer(instance, v.id, v.party || undefined, role)}
          onDone={() => { setModal(null); bump(); }}
          onError={(e) => setTopNotice(renderActionError(e, "accept failed"))}
        />
      )}
      {modal?.kind === "allocate" && active && (
        <AllocateModal
          instance={instance}
          symbol={modal.symbol}
          role={role}
          parties={parties}
          onPartiesChanged={() => bump()}
          onClose={() => setModal(null)}
          onDone={(allocationId) => {
            setModal(null);
            setDetailTab("allocations");
            bump();
            setTopNotice({
              tone: "ok",
              text: `Allocation created (${allocationId.slice(0, 12)}…). Manage it from the Allocations tab.`,
            });
          }}
          onError={(e) => setTopNotice(renderActionError(e, "allocate failed"))}
        />
      )}
    </section>
  );
}

// From/To/Amount plus a live coin-selection preview (dry-runs as From +
// Amount fill in, showing which Holding contracts get consumed).
function TransferModal({
  instance, symbol, role, parties, onPartiesChanged, onClose, onDone, onError,
}: {
  instance: string;
  symbol: string;
  role: Role;
  parties: PartyRef[];
  onPartiesChanged?: () => void;
  onClose: () => void;
  // offered set when a pending TransferInstruction needs routing to Accept;
  // undefined when the transfer already settled.
  onDone: (offered?: { instructionId: string; receiver: string }) => void;
  onError: (e: unknown) => void;
}) {
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const [amount, setAmount] = useState("");
  const [reason, setReason] = useState("");
  const [autoAccept, setAutoAccept] = useState(true);
  const [busy, setBusy] = useState(false);
  const [plan, setPlan] = useState<import("../api").TransferPlan | null>(null);
  const [planError, setPlanError] = useState<string | null>(null);
  const [planPending, setPlanPending] = useState(false);

  useEffect(() => {
    if (!from || !amount) {
      setPlan(null);
      setPlanError(null);
      setPlanPending(false);
      return;
    }
    setPlan(null);
    setPlanError(null);
    setPlanPending(true);
    let cancelled = false;
    const t = setTimeout(() => {
      planTransfer(instance, symbol, from, amount, role)
        .then((p) => {
          if (!cancelled) {
            setPlan(p);
            setPlanPending(false);
          }
        })
        .catch((err: unknown) => {
          if (!cancelled) {
            setPlan(null);
            setPlanError(err instanceof ApiError ? err.message : "could not compute transfer plan");
            setPlanPending(false);
          }
        });
    }, 350);
    return () => { cancelled = true; clearTimeout(t); };
  }, [instance, symbol, from, amount, role]);

  async function onSubmit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    try {
      const res = await transferToken(instance, symbol, from, to, amount, reason || undefined, role, autoAccept, false);
      // A non-auto-accept Offer returns an instruction id; anything settled just closes.
      onDone(!res.settled && res.transferInstructionId
        ? { instructionId: res.transferInstructionId, receiver: to }
        : undefined);
    } catch (err) {
      onError(err);
    } finally {
      setBusy(false);
    }
  }

  return (
    <ModalShell title={`Transfer ${symbol}`} onClose={onClose}>
      <form onSubmit={onSubmit} style={{ display: "grid", gap: 10, minWidth: 0 }}>
        <Field label="From party">
          <PartyPicker instance={instance} role={role} parties={parties} value={from} onChange={setFrom} onPartiesChanged={onPartiesChanged} placeholder="Select sender" />
        </Field>
        <Field label="To party">
          <PartyPicker instance={instance} role={role} parties={parties} value={to} onChange={setTo} onPartiesChanged={onPartiesChanged} placeholder="Select recipient" />
        </Field>
        <Field label="Amount"><input value={amount} onChange={(e) => setAmount(e.target.value)} style={input} required /></Field>
        {planError && <div role="alert" style={{ color: W.err, fontSize: fs.meta, overflowWrap: "anywhere" }}>{planError}</div>}
        <Field label="Reason (optional)"><input value={reason} onChange={(e) => setReason(e.target.value)} style={input} /></Field>
        <label style={{ display: "flex", alignItems: "flex-start", gap: 8, color: W.text2, fontSize: fs.meta, cursor: "pointer", minWidth: 0 }}>
          <input type="checkbox" checked={autoAccept} onChange={(e) => setAutoAccept(e.target.checked)} style={{ marginTop: 2, flexShrink: 0 }} />
          <span style={{ minWidth: 0, overflowWrap: "anywhere" }}>
            Auto-accept (settle in one step. You own the receiver on LocalNet.)
          </span>
        </label>
        {/* Atomic batching is shown but not selectable: on this Splice version
            ExecuteBatch cannot rebind the accept leg to the instruction the
            transfer leg creates, so every submit fails. Offering an enabled
            control whose only outcome is an error is worse than showing it
            unavailable, so the checkbox stays visible (the CLI has --atomic,
            and this documents the gap) but cannot be armed. */}
        <label style={{ display: "flex", alignItems: "flex-start", gap: 8, color: W.dim, fontSize: fs.meta, cursor: "not-allowed", minWidth: 0 }}>
          <input type="checkbox" checked={false} disabled title="Unavailable on this Splice version" readOnly style={{ marginTop: 2, flexShrink: 0 }} />
          <span style={{ minWidth: 0, overflowWrap: "anywhere" }}>
            Atomic — batch transfer + accept into one all-or-nothing transaction{" "}
            <span style={{ color: W.faint }}>(unavailable on this Splice version)</span>
          </span>
        </label>

        {plan && (
          <div style={{ background: W.surface2, border: `1px solid ${W.border}`, borderRadius: 4, padding: "10px 12px", minWidth: 0, overflow: "hidden" }}>
            <div style={{ color: W.dim, fontSize: fs.meta, fontWeight: 500, marginBottom: 6 }}>
              Coin selection preview
            </div>
            {plan.sufficient ? (
              <div style={{ display: "grid", gap: 4, fontFamily: wMono, fontSize: fs.label, minWidth: 0 }}>
                {plan.inputs.map((i) => (
                  <div key={i.contract_id} style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8, minWidth: 0 }}>
                    <span style={{ display: "inline-flex", alignItems: "center", gap: 6, color: W.text2, minWidth: 0, overflow: "hidden" }}>
                      <MonoId value={i.contract_id} size={11.5} color={W.text2} /> consume
                    </span>
                    <span style={{ color: W.err, fontVariantNumeric: "tabular-nums", flexShrink: 0 }}>−{i.amount}</span>
                  </div>
                ))}
                <div style={{ display: "flex", justifyContent: "space-between", gap: 8, minWidth: 0 }}>
                  <span style={{ color: W.text2, minWidth: 0, overflowWrap: "anywhere" }}>→ {shortParty(to || from)} receive</span>
                  <span style={{ color: W.ok, fontVariantNumeric: "tabular-nums", flexShrink: 0 }}>+{amount}</span>
                </div>
                {Number(plan.change) > 0 && (
                  <div style={{ display: "flex", justifyContent: "space-between", gap: 8, minWidth: 0 }}>
                    <span style={{ color: W.text2, minWidth: 0, overflowWrap: "anywhere" }}>→ {shortParty(from)} change</span>
                    <span style={{ color: W.ok, fontVariantNumeric: "tabular-nums", flexShrink: 0 }}>+{plan.change}</span>
                  </div>
                )}
                <div style={{ height: 1, background: W.border, margin: "3px 0" }} />
                <div style={{ display: "flex", justifyContent: "space-between", color: W.dim, gap: 8, minWidth: 0 }}>
                  <span style={{ overflowWrap: "anywhere" }}>{plan.inputs.length} input {plan.inputs.length === 1 ? "contract" : "contracts"} · total {plan.total_input}</span>
                </div>
              </div>
            ) : (
              <div style={{ color: W.warn, fontSize: fs.meta, overflowWrap: "anywhere" }}>
                Insufficient: holds {plan.total_input}, short {plan.shortfall}.
              </div>
            )}
          </div>
        )}

        <div style={{ display: "flex", justifyContent: "flex-end", gap: 6, flexWrap: "wrap", minWidth: 0 }}>
          <Button variant="ghost" size="md" onClick={onClose}>Cancel</Button>
          <Button
            variant="primary"
            size="md"
            type="submit"
            disabled={busy || planPending || !!planError || !from || !to || !amount || (plan ? !plan.sufficient : false)}
          >
            {busy ? "Submitting…" : "Transfer"}
          </Button>
        </div>
      </form>
    </ModalShell>
  );
}

// Creates a V2 DvP allocation: authorizer + receiver + amount, a
// settlement deadline, and a committed toggle (locks funds until then).
function AllocateModal({
  instance, symbol, role, parties, onPartiesChanged, onClose, onDone, onError,
}: {
  instance: string;
  symbol: string;
  role: string;
  parties: PartyRef[];
  onPartiesChanged?: () => void;
  onClose: () => void;
  onDone: (allocationId: string) => void;
  onError: (e: unknown) => void;
}) {
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const [amount, setAmount] = useState("");
  const [deadline, setDeadline] = useState("");
  const [committed, setCommitted] = useState(false);
  const [busy, setBusy] = useState(false);

  async function onSubmit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    try {
      const res = await allocateToken(instance, symbol, {
        from,
        to,
        amount,
        settlement_deadline: deadline || undefined,
        committed,
      }, role);
      onDone(res.allocationId);
    } catch (err) {
      onError(err);
    } finally {
      setBusy(false);
    }
  }

  return (
    <ModalShell title={`Allocate ${symbol}`} onClose={onClose}>
      <form onSubmit={onSubmit} style={{ display: "grid", gap: 10 }}>
        <Field label="Authorizer (from)">
          <PartyPicker instance={instance} role={role} parties={parties} value={from} onChange={setFrom} onPartiesChanged={onPartiesChanged} placeholder="Select authorizer" />
        </Field>
        <Field label="Receiver (to)">
          <PartyPicker instance={instance} role={role} parties={parties} value={to} onChange={setTo} onPartiesChanged={onPartiesChanged} placeholder="Select receiver" />
        </Field>
        <Field label="Amount"><input value={amount} onChange={(e) => setAmount(e.target.value)} style={input} required /></Field>
        <Field label="Settlement deadline (optional, RFC3339 or duration e.g. 1h)">
          <input value={deadline} onChange={(e) => setDeadline(e.target.value)} style={input} placeholder="1h" />
        </Field>
        <label style={{ display: "flex", alignItems: "center", gap: 8, color: W.text2, fontSize: fs.meta, cursor: "pointer" }}>
          <input type="checkbox" checked={committed} onChange={(e) => setCommitted(e.target.checked)} />
          Committed (lock funds until the deadline — no early withdraw)
        </label>
        {committed && !deadline && (
          <div role="status" style={{ ...notice("warn") }}>
            A committed allocation with no deadline can never be withdrawn early. Set a deadline unless that's intended.
          </div>
        )}
        <div style={{ display: "flex", justifyContent: "flex-end", gap: 6 }}>
          <Button variant="ghost" size="md" onClick={onClose}>Cancel</Button>
          <Button variant="primary" size="md" type="submit" disabled={busy || !from || !to || !amount}>
            {busy ? "Allocating…" : "Allocate"}
          </Button>
        </div>
      </form>
    </ModalShell>
  );
}

// expiryLabel renders a transfer offer's executeBefore as a compact,
// human relative string ("in 23h", "<1m", "expired"). "—" when unset.
// Floors each bucket so it never overstates the time left (rounding up
// could show "in 1h" on an offer with 31 minutes to live).
function expiryLabel(iso?: string): { text: string; expired: boolean } {
  if (!iso) return { text: "—", expired: false };
  const ms = new Date(iso).getTime() - Date.now();
  if (Number.isNaN(ms)) return { text: "—", expired: false };
  if (ms <= 0) return { text: "expired", expired: true };
  const mins = Math.floor(ms / 60000);
  if (mins < 1) return { text: "<1m", expired: false };
  if (mins < 60) return { text: `in ${mins}m`, expired: false };
  const hrs = Math.floor(mins / 60);
  if (hrs < 48) return { text: `in ${hrs}h`, expired: false };
  return { text: `in ${Math.floor(hrs / 24)}d`, expired: false };
}

// Lists the pending V2 transfer offers (TransferInstructions awaiting the
// receiver's acceptance) with a per-row Accept. Not instrument-scoped —
// shows every visible offer, mirroring AllocationsPanel. This is what turns
// "paste a transfer instruction id" into "click Accept on the offer".
function PendingOffersPanel({
  offers, err, truncated, aliases, accepting, onAccept, onAcceptById,
}: {
  offers: TransferSummary[] | null;
  err: string | null;
  truncated: boolean;
  aliases: AliasMap;
  accepting: Set<string>;
  onAccept: (id: string, receiver: string) => void;
  onAcceptById: () => void;
}) {
  return (
    <>
      <div style={{ display: "flex", alignItems: "center", margin: "12px 0 8px" }}>
        <h4 style={{ color: W.text2, margin: 0 }}>
          Pending offers <span style={{ color: W.dim, fontWeight: 400, fontSize: fs.meta }}>· transfers awaiting acceptance across all instruments</span>
        </h4>
        <span style={{ marginLeft: "auto" }}>
          <Button variant="ghost" size="sm" onClick={onAcceptById} title="Accept a transfer by pasting its instruction id">Accept by id…</Button>
        </span>
      </div>
      {err && <div role="alert" style={{ color: W.err, fontSize: fs.meta }}>{err}</div>}
      {offers === null && !err && <div style={{ color: W.dim, fontSize: fs.meta }}>Loading offers…</div>}
      {offers !== null && (
        <table style={{ width: "100%", borderCollapse: "collapse", fontSize: fs.data }}>
          <thead>
            <tr style={{ color: W.dim, textAlign: "left" }}>
              <th style={th}>OFFER</th>
              <th style={th}>FROM</th>
              <th style={th}>TO</th>
              <th style={th}>INSTRUMENT</th>
              <th style={thNum}>AMOUNT</th>
              <th style={th}>EXPIRES</th>
              <th style={th}></th>
            </tr>
          </thead>
          <tbody>
            {offers.map((o) => {
              const exp = expiryLabel(o.execute_before);
              return (
                <tr key={o.contract_id}>
                  <td style={td}><MonoId value={o.contract_id} size={11.5} color={W.mag} /></td>
                  <td style={td}>{partyLabel(aliases, o.sender)}</td>
                  <td style={td}>{partyLabel(aliases, o.receiver)}</td>
                  <td style={{ ...td, fontFamily: wMono, fontSize: fs.label, color: W.text2 }}>{o.instrument_id}</td>
                  <td style={tdNum}>{o.amount}</td>
                  <td style={{ ...td, color: exp.expired ? W.err : W.dim, fontSize: fs.label }}>{exp.text}</td>
                  <td style={{ ...td, textAlign: "right", whiteSpace: "nowrap" }}>
                    <Button
                      variant="secondary"
                      size="sm"
                      icon={<IcCheck />}
                      onClick={() => onAccept(o.contract_id, o.receiver)}
                      disabled={exp.expired || accepting.has(o.contract_id)}
                      title={exp.expired ? "This offer has expired and can no longer be accepted" : `Accept as ${partyLabel(aliases, o.receiver)}`}
                    >{accepting.has(o.contract_id) ? "Accepting…" : "Accept"}</Button>
                  </td>
                </tr>
              );
            })}
            {offers.length === 0 && (
              <tr><td colSpan={7} style={{ ...td, color: W.dim }}>No pending offers. A transfer sent without auto-accept waits here for its receiver.</td></tr>
            )}
          </tbody>
        </table>
      )}
      {truncated && (
        <div style={{ color: W.dim, fontSize: fs.micro, marginTop: 6 }}>Showing the first offers — more exist than the scan cap.</div>
      )}
    </>
  );
}

// Lists ready-to-settle V2 allocations with per-row settle / withdraw /
// cancel. Not instrument-scoped — shows every visible allocation.
function AllocationsPanel({
  allocations, err, aliases, onAllocate, onWithdraw, onCancel,
}: {
  allocations: AllocationSummary[] | null;
  err: string | null;
  aliases: AliasMap;
  onAllocate: () => void;
  onWithdraw: (id: string) => void;
  onCancel: (id: string) => void;
}) {
  return (
    <>
      <div style={{ display: "flex", alignItems: "center", margin: "12px 0 8px" }}>
        <h4 style={{ color: W.text2, margin: 0 }}>
          Allocations <span style={{ color: W.dim, fontWeight: 400, fontSize: fs.meta }}>· ready-to-settle DvP approvals across all instruments</span>
        </h4>
        <span style={{ marginLeft: "auto" }}>
          <Button variant="secondary" size="sm" icon={<IcPlus />} onClick={onAllocate}>New allocation</Button>
        </span>
      </div>
      {err && <div role="alert" style={{ color: W.err, fontSize: fs.meta }}>{err}</div>}
      {allocations === null && !err && <div style={{ color: W.dim, fontSize: fs.meta }}>Loading allocations…</div>}
      {allocations !== null && (
        <table style={{ width: "100%", borderCollapse: "collapse", fontSize: fs.data }}>
          <thead>
            <tr style={{ color: W.dim, textAlign: "left" }}>
              <th style={th}>ALLOCATION</th>
              <th style={th}>SETTLEMENT</th>
              <th style={th}>AUTHORIZER</th>
              <th style={thNum}>LEGS</th>
              <th style={th}>STATUS</th>
              <th style={th}></th>
            </tr>
          </thead>
          <tbody>
            {allocations.map((a) => (
              <tr key={a.contract_id}>
                <td style={td}><MonoId value={a.contract_id} size={11.5} color={W.mag} /></td>
                <td style={{ ...td, fontFamily: wMono, fontSize: fs.label, color: W.text2 }}>{a.settlement_id || "·"}</td>
                <td style={td}>{partyLabel(aliases, a.authorizer)}</td>
                <td style={tdNum}>{a.leg_count}</td>
                <td style={td}>
                  <span style={{ display: "inline-flex", alignItems: "center", gap: 5, color: W.text2, fontSize: fs.label }}>
                    <Dot color={a.committed ? W.warn : W.ok} size={5} />
                    {a.status}{a.committed ? " · committed" : ""}
                  </span>
                </td>
                <td style={{ ...td, textAlign: "right", whiteSpace: "nowrap" }}>
                  <span style={{ display: "inline-flex", gap: 4, justifyContent: "flex-end" }}>
                    <Button variant="ghost" size="sm" onClick={() => onWithdraw(a.contract_id)} title={a.committed ? "Committed: only after the settlement deadline" : "Withdraw this allocation"}>Withdraw</Button>
                    <Button variant="danger" size="sm" icon={<IcX />} onClick={() => onCancel(a.contract_id)} title="Cancel this allocation">Cancel</Button>
                  </span>
                </td>
              </tr>
            ))}
            {allocations.length === 0 && (
              <tr><td colSpan={6} style={{ ...td, color: W.dim }}>No allocations yet. Create one with “New allocation”.</td></tr>
            )}
          </tbody>
        </table>
      )}
    </>
  );
}

// KPI strip from one ACS scan. Circulating == total supply on a UTXO ledger.
//
// `token create` records a declared initial supply but mints nothing, so a
// freshly created instrument reads 0. Annotate the supply tile with what
// was declared while the two differ, so that zero is explained rather than
// looking broken; once the declared amount is fully minted the note drops
// away and the tile is just the number.
function KpiRow({ s, narrow }: { s: InstrumentSummary; narrow: boolean }) {
  // The declared-vs-minted note (supplyNote) rides under the Total-supply
  // cell's fixed caption when the two disagree — kept from the supply-cap
  // work, additive to the mockup's "minted, less burns" sub-label.
  const note = supplyNote(s);
  const over = !!note && note.includes("over by");
  // 4-across on desktop, 2×2 on a narrow viewport so the strip never forces
  // horizontal scroll.
  const cols = narrow ? 2 : 4;
  const cards: Array<{ label: string; value: string; full?: string; sub: string; note?: string }> = [
    { label: "Total supply", value: statAmount(s.total_supply), full: s.total_supply, sub: "minted, less burns", note },
    { label: "In circulation", value: statAmount(s.total_supply), full: s.total_supply, sub: "sum of all holdings" },
    { label: "Holders", value: String(s.holder_count), sub: "parties with a balance" },
    { label: "Holding contracts", value: String(s.contract_count), sub: "UTXOs" },
  ];
  return (
    // One bordered strip, four cells split by hairlines — reads as a single
    // object, not four cards.
    <div
      role="group"
      aria-label="Instrument summary"
      style={{
        background: W.surface,
        border: `1px solid ${W.border}`,
        borderRadius: R.card,
        display: "grid",
        gridTemplateColumns: `repeat(${cols}, minmax(0, 1fr))`,
        overflow: "hidden",
        margin: "16px 0 4px",
      }}
    >
      {cards.map((c, i) => (
        <div
          key={c.label}
          style={{
            padding: 14,
            display: "flex",
            flexDirection: "column",
            gap: 5,
            borderRight: i % cols !== cols - 1 ? `1px solid ${W.border}` : "none",
            borderBottom: i < cards.length - cols ? `1px solid ${W.border}` : "none",
          }}
        >
          <div style={{ ...wideCaps, fontSize: fs.micro, color: W.dim }}>{c.label}</div>
          <div
            title={c.full && c.full !== c.value ? c.full : undefined}
            style={{
              fontFamily: wMono,
              fontSize: fs.title,
              color: W.text,
              fontVariantNumeric: "tabular-nums",
              overflow: "hidden",
              textOverflow: "ellipsis",
              whiteSpace: "nowrap",
            }}
          >
            {c.value}
          </div>
          <div style={{ fontSize: fs.label, color: W.faint }}>{c.sub}</div>
          {c.note && <div style={{ fontSize: fs.micro, color: over ? W.warn : W.dim }}>{c.note}</div>}
        </div>
      ))}
    </div>
  );
}

// supplyNote annotates the supply tile while minted and declared disagree:
// "declared 2,001" under the cap, and an explicit over-supply note for
// instruments minted past it before the cap was enforced. Returns undefined
// once the two agree, so a settled instrument is just its number.
function supplyNote(s: InstrumentSummary): string | undefined {
  if (!s.declared_supply) return undefined;
  const declared = Number(s.declared_supply);
  const minted = Number(s.total_supply || "0");
  if (!Number.isFinite(declared) || !Number.isFinite(minted)) return undefined;
  if (minted === declared) return undefined;
  if (minted > declared) {
    return `declared ${statAmount(s.declared_supply)} · over by ${statAmount(String(minted - declared))}`;
  }
  return `declared ${statAmount(s.declared_supply)}`;
}

// remainingToMint reports how much of the declared initial supply has not
// been minted yet, or "" when nothing is outstanding (or no supply was
// declared). Drives both the supply-tile annotation and the mint CTA.
function remainingToMint(s: InstrumentSummary): string {
  if (!s.declared_supply) return "";
  const declared = Number(s.declared_supply);
  const minted = Number(s.total_supply || "0");
  if (!Number.isFinite(declared) || !Number.isFinite(minted)) return "";
  const rem = declared - minted;
  return rem > 0 ? String(rem) : "";
}

// Group thousands, cap at two decimals; non-numeric strings pass through.
function statAmount(raw: string): string {
  const n = Number(raw);
  if (!Number.isFinite(n)) return raw;
  return n.toLocaleString("en-US", { maximumFractionDigits: 2 });
}

// Holders + their holding-contract UTXOs in one nested card: each party row
// (balance / share bar / UTXO count) expands to the UTXOs it's made of, with
// a locked badge. Replaces the old split HolderDistribution + Holdings
// tables — "holder distribution" appeared twice; now once, with the UTXO
// breakdown nested under the holder it belongs to.
function HoldersCard({
  s, aliases, adminParty, expanded, contracts, onToggle, source, sym, scannedAt, instance,
}: {
  s: InstrumentSummary;
  aliases: AliasMap;
  adminParty: string;
  expanded: string | null;
  contracts: HoldingContract[];
  onToggle: (party: string) => void;
  source: HoldingSource;
  sym: string;
  scannedAt: string;
  instance: string;
}) {
  return (
    <div style={{ background: W.surface, border: `1px solid ${W.border}`, borderRadius: R.card, overflow: "hidden", marginTop: 14 }}>
      <div style={{ padding: "12px 14px", borderBottom: `1px solid ${W.border}`, display: "flex", alignItems: "baseline", gap: 12, flexWrap: "wrap" }}>
        <span style={{ fontSize: fs.lead, fontWeight: 600, color: W.text }}>Holders</span>
        <span style={{ fontSize: fs.meta, color: W.dim }}>share of supply · expand a party for its holding contracts</span>
      </div>
      {source === "registry" && (
        <div role="status" style={{ ...notice("warn"), margin: 14 }}>
          No live ledger reachable for <code>{instance}</code>. These are
          <b> registry pseudo-balances</b> — local bookkeeping that shows the issuer
          holding the full supply and everyone else zero, <b>not</b> on-ledger holdings.
          Start the instance to see real balances.
        </div>
      )}
      <table style={{ width: "100%", borderCollapse: "collapse", fontSize: fs.data }}>
        <thead>
          <tr style={{ color: W.dim, textAlign: "left", background: W.surface2 }}>
            <th style={th}>PARTY</th>
            <th style={thNum}>BALANCE</th>
            <th style={th}>SHARE</th>
            <th style={thNum}>UTXOS</th>
          </tr>
        </thead>
        <tbody>
          {s.holders.map((h) => {
            const pct = Number(h.pct_of_supply) || 0;
            const isOpen = expanded === h.party;
            return (
              <Fragment key={h.party}>
                <tr
                  onClick={() => onToggle(h.party)}
                  tabIndex={0}
                  aria-expanded={isOpen}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      onToggle(h.party);
                    }
                  }}
                  style={{ cursor: "pointer", background: isOpen ? W.selRow : "transparent", transition: `background-color ${FAST}` }}
                >
                  <td style={td}>
                    <span style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
                      <span style={{ color: isOpen ? W.brand : W.dim, display: "inline-flex", width: 14 }}>
                        {isOpen ? <IcChevronDown size={12} /> : <IcChevronRight size={12} />}
                      </span>
                      {partyLabel(aliases, h.party)}
                      {h.party === adminParty && <span style={{ fontSize: fs.label, color: W.faint }}>issuer</span>}
                    </span>
                  </td>
                  <td style={tdNum}>{h.balance}</td>
                  <td style={td}>
                    <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
                      <div style={{ flex: 1, height: 6, background: W.inset, borderRadius: 2, minWidth: 40 }}>
                        <div style={{ width: `${Math.min(100, pct)}%`, height: "100%", background: W.brand, borderRadius: 2 }} />
                      </div>
                      <span style={{ fontFamily: wMono, fontVariantNumeric: "tabular-nums", color: W.text2, fontSize: fs.meta, minWidth: 44, textAlign: "right" }}>
                        {h.pct_of_supply}%
                      </span>
                    </div>
                  </td>
                  <td style={{ ...tdNum, color: W.text2 }}>{h.contract_count}</td>
                </tr>
                {isOpen && (contracts ?? []).map((c) => (
                  <tr key={c.contract_id} style={{ background: W.inset }}>
                    <td style={{ ...td, paddingLeft: 34, fontSize: fs.label }}>
                      <span style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
                        <span style={{ color: W.dim, fontFamily: wMono }}>└</span>
                        <MonoId value={c.contract_id} size={11} color={W.dim} />
                        {c.locked && (
                          <span style={{ display: "inline-flex", alignItems: "center", gap: 4, color: W.warn, fontSize: fs.micro, border: `1px solid ${W.warnBorder}`, background: W.warnBg, borderRadius: R.control, padding: "0 5px", height: 16 }}>
                            <Dot color={W.warn} size={5} /> locked
                          </span>
                        )}
                      </span>
                    </td>
                    <td style={{ ...tdNum, color: W.text2 }}>{c.amount}</td>
                    <td style={td} />
                    <td style={td} />
                  </tr>
                ))}
                {isOpen && (contracts ?? []).length === 0 && (
                  <tr><td colSpan={4} style={{ ...td, paddingLeft: 34, color: W.dim, fontSize: fs.label }}>Loading contracts…</td></tr>
                )}
              </Fragment>
            );
          })}
          {s.holders.length === 0 && (
            <tr><td colSpan={4} style={{ ...td, color: W.dim }}>No holdings yet.</td></tr>
          )}
        </tbody>
      </table>
      <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12, flexWrap: "wrap", padding: "9px 14px", background: W.sunken, borderTop: `1px solid ${W.border}`, fontFamily: wMono, fontSize: fs.label, color: W.faint }}>
        <span>dpm localnet token balance --symbol {sym}</span>
        <span>{source === "registry" ? "registry balances" : "ledger balances"}{scannedAt && ` · scanned ${scannedAt}`}</span>
      </div>
    </div>
  );
}

// Transfer/mint/burn history from the ledger stream, one netted
// transaction per row, newest-first. `onLoadMore` grows `limit`;
// `truncated` means the backend's scan was capped (partial history).
function ActivityFeed({
  events,
  err,
  aliases,
  limit,
  truncated,
  onLoadMore,
}: {
  events: ActivityEvent[] | null;
  err: string | null;
  aliases: AliasMap;
  limit: number;
  truncated: boolean;
  onLoadMore: () => void;
}) {
  if (err) return <div role="alert" style={{ color: W.err, fontSize: fs.data, marginTop: 12 }}>{err}</div>;
  if (events === null) return <div style={{ color: W.dim, fontSize: fs.data, marginTop: 12 }}>Scanning ledger history…</div>;
  if (events.length === 0)
    return <div style={{ color: W.dim, fontSize: fs.data, marginTop: 12 }}>No activity for this instrument yet.</div>;

  // A full page may have older movements clipped off — offer to grow it.
  const maybeMore = events.length >= limit;

  const tone: Record<ActivityEvent["kind"], string> = {
    mint: W.brand,
    burn: W.err,
    transfer: W.warn,
  };
  const kindLabel: Record<ActivityEvent["kind"], string> = {
    mint: "Mint",
    burn: "Burn",
    transfer: "Transfer",
  };
  const fmtParties = (ps?: { party: string; amount: string }[]) =>
    !ps || ps.length === 0
      ? "·"
      : ps.map((p) => `${partyLabel(aliases, p.party)} ${p.amount}`).join(", ");
  // Provenance: "event_log" = admin's authoritative events; "transaction"
  // = netted from HoldingV2 create/archive deltas.
  const sourceLabel = (s: ActivityEvent["source"]) =>
    s === "event_log" ? "EventLog" : "derived";
  return (
    <>
    <div style={{ display: "flex", alignItems: "center", gap: 8, marginTop: 12, color: W.dim, fontSize: fs.meta }}>
      <span>
        Showing {events.length} {events.length === 1 ? "movement" : "movements"}, newest first
        {truncated && <span style={{ color: W.warn }}> · ledger scan capped, older movements omitted</span>}
      </span>
    </div>
    <table style={{ width: "100%", borderCollapse: "collapse", fontSize: fs.data, marginTop: 6 }}>
      <thead>
        <tr style={{ color: W.dim, textAlign: "left" }}>
          <th style={th}>TIME</th>
          <th style={th}>KIND</th>
          <th style={th}>SOURCE</th>
          <th style={thNum}>AMOUNT</th>
          <th style={th}>FROM</th>
          <th style={th}>TO</th>
        </tr>
      </thead>
      <tbody>
        {events.map((e) => (
          <tr key={e.offset}>
            <td style={{ ...td, color: W.dim, fontSize: fs.label, fontFamily: wMono, fontVariantNumeric: "tabular-nums" }}>
              {e.record_time ? e.record_time.replace("T", " ").slice(0, 19) : `@${e.offset}`}
            </td>
            <td style={td}>
              <span
                style={{
                  display: "inline-flex",
                  alignItems: "center",
                  gap: 5,
                  color: tone[e.kind],
                  border: `1px solid ${tint(tone[e.kind], 34)}`,
                  background: tint(tone[e.kind], 13),
                  borderRadius: R.control,
                  padding: "1px 7px",
                  fontSize: fs.label,
                }}
              >
                <Dot color={tone[e.kind]} size={5} />
                {kindLabel[e.kind]}
              </span>
            </td>
            <td
              style={{ ...td, color: W.dim, fontSize: fs.label }}
              title={
                e.source === "event_log"
                  ? "Authoritative EventLog_HoldingsChange event from the instrument admin"
                  : "Derived by netting HoldingV2 create/archive deltas"
              }
            >
              {sourceLabel(e.source)}
            </td>
            <td style={tdNum}>{e.amount}</td>
            <td style={{ ...td, fontFamily: wMono, color: W.text2 }}>{fmtParties(e.senders)}</td>
            <td style={{ ...td, fontFamily: wMono, color: W.text2 }}>{fmtParties(e.receivers)}</td>
          </tr>
        ))}
      </tbody>
    </table>
    {maybeMore && (
      <div style={{ display: "flex", justifyContent: "center", marginTop: 10 }}>
        <Button variant="secondary" size="sm" icon={<IcChevronDown />} onClick={onLoadMore}>
          Load more
        </Button>
      </div>
    )}
    </>
  );
}

// Party × instrument balance table from one ACS scan; only parties the
// role's JWT can read appear. Filterable to one token's column.
function MatrixLens({
  matrix,
  err,
  aliases,
  filter,
  onFilter,
}: {
  matrix: BalanceMatrix | null;
  err: string | null;
  aliases: AliasMap;
  filter: string | null;
  onFilter: (s: string | null) => void;
}) {
  if (err) return <div role="alert" style={{ color: W.err, fontSize: fs.data }}>{err}</div>;
  if (!matrix) return <div style={{ color: W.dim, fontSize: fs.data }}>Scanning ACS…</div>;

  const syms = matrix.instruments.map((i) => i.symbol ?? i.instrument_id);
  const symByInst: Record<string, string> = {};
  matrix.instruments.forEach((i) => { symByInst[i.instrument_id] = i.symbol ?? i.instrument_id; });
  const amt: Record<string, Record<string, string>> = {};
  matrix.cells.forEach((c) => {
    (amt[c.party] ??= {})[symByInst[c.instrument_id]] = c.amount;
  });
  const totals: Record<string, string> = {};
  matrix.totals.forEach((t) => { totals[symByInst[t.instrument_id]] = t.amount; });
  const parties = [...matrix.parties].sort();

  // Filter to one token's column when selected; the All chip restores the
  // full every-party × every-token grid.
  const active = filter && syms.includes(filter) ? filter : null;
  const shownSyms = active ? [active] : syms;

  const chip = (label: string, value: string | null, on: boolean) => (
    <button
      key={label}
      onClick={() => onFilter(value)}
      aria-pressed={on}
      style={{
        padding: "4px 12px", fontSize: fs.meta, borderRadius: 2, border: "none", cursor: "pointer",
        fontWeight: 600, whiteSpace: "nowrap",
        background: on ? W.brand : "transparent",
        color: on ? W.onAccent : W.dim,
      }}
    >
      {label}
    </button>
  );

  return (
    <div style={{ background: W.surface, border: `1px solid ${W.border}`, borderRadius: 4, padding: 16, overflowX: "auto" }}>
      <div style={{ display: "flex", gap: 4, flexWrap: "wrap", background: W.surface2, borderRadius: 4, padding: 3, width: "fit-content", maxWidth: "100%", border: `1px solid ${W.border}`, marginBottom: 10 }}>
        {chip("All tokens", null, active === null)}
        {syms.map((s) => chip(s, s, active === s))}
      </div>
      <div style={{ color: W.dim, fontSize: fs.meta, marginBottom: 10 }}>
        {active ? (
          <>{parties.length} {parties.length === 1 ? "party" : "parties"} · balances of <span style={{ color: W.text }}>{active}</span> only.</>
        ) : (
          <>{parties.length} {parties.length === 1 ? "party" : "parties"} × {syms.length} {syms.length === 1 ? "instrument" : "instruments"}. Every readable party's balance of every instrument, in one ACS scan.</>
        )}
      </div>
      <table style={{ width: "100%", borderCollapse: "collapse", fontSize: fs.data }}>
        <thead>
          <tr style={{ color: W.dim, textAlign: "left" }}>
            <th style={th}>PARTY ╲ TOKEN</th>
            {shownSyms.map((s) => <th key={s} style={{ ...th, textAlign: "right" }}>{s}</th>)}
          </tr>
        </thead>
        <tbody>
          {parties.map((p) => (
            <tr key={p}>
              <td style={td}>{partyLabel(aliases, p)}</td>
              {shownSyms.map((s) => (
                <td key={s} style={{ ...tdNum, color: amt[p]?.[s] ? W.text : W.dim }}>
                  {amt[p]?.[s] ?? "·"}
                </td>
              ))}
            </tr>
          ))}
          <tr>
            <td style={{ ...td, color: W.dim, fontWeight: 600, fontSize: fs.meta }}>Σ total</td>
            {shownSyms.map((s) => (
              <td key={s} style={{ ...tdNum, fontWeight: 600 }}>{totals[s] ?? ""}</td>
            ))}
          </tr>
          {parties.length === 0 && (
            <tr><td colSpan={shownSyms.length + 1} style={{ ...td, color: W.dim }}>No holdings visible to this role.</td></tr>
          )}
        </tbody>
      </table>
    </div>
  );
}

function Header({ right, subtitle }: { right?: React.ReactNode; subtitle?: React.ReactNode }) {
  return (
    <header style={{ display: "flex", alignItems: "baseline", gap: 12, flexWrap: "wrap", rowGap: 10 }}>
      <h1 style={{ color: W.text, fontSize: fs.title, fontWeight: 600, margin: 0 }}>Instruments</h1>
      <span style={{ color: W.dim, fontSize: fs.meta }}>
        {subtitle ?? "Token Standard instruments + actions"}
      </span>
      <span style={{ marginLeft: "auto", alignSelf: "center" }}>{right}</span>
    </header>
  );
}

// Top-level act-as identity picker: selecting a role re-plumbs it
// through every token API call (read + write) so the whole screen speaks
// the ledger as that identity.
function RoleSwitcher({
  role,
  roles,
  onChange,
}: {
  role: Role;
  roles: readonly Role[];
  onChange: (r: Role) => void;
}) {
  return (
    <div
      role="group"
      aria-label="Act-as identity"
      style={{
        display: "flex",
        gap: 1,
        padding: 3,
        background: W.border,
        border: `1px solid ${W.border}`,
        borderRadius: 2,
      }}
    >
      {roles.map((id) => {
        const active = id === role;
        return (
          <button
            key={id}
            aria-pressed={active}
            onClick={() => onChange(id)}
            style={{
              display: "flex",
              alignItems: "center",
              gap: 7,
              padding: "5px 10px",
              borderRadius: R.control,
              border: "none",
              background: active ? tint(W.brand, 16) : "transparent",
              cursor: active ? "default" : "pointer",
              fontSize: fs.meta,
              fontFamily: wMono,
              fontWeight: active ? 600 : 500,
              color: active ? W.text : W.dim,
              transition: `background-color ${FAST}`,
            }}
          >
            <RoleDot role={id} order={roles} />
            {id}
          </button>
        );
      })}
    </div>
  );
}

function RoleDot({ role, order }: { role: Role; order: readonly Role[] }) {
  return (
    <span
      aria-hidden
      style={{
        width: 14,
        height: 14,
        borderRadius: "50%",
        background: participantColor(role, order),
        color: W.onAccent,
        display: "flex",
        alignItems: "center",
        justifyContent: "center",
        fontWeight: 600,
        fontSize: fs.micro,
      }}
    >
      {role[0].toUpperCase()}
    </span>
  );
}

// List/allocate/forget aliased parties. New parties show immediately in
// the matrix/activity (the scan grants read-as for every registered party).
function PartyManagerModal({
  instance,
  role,
  synchronizers,
  parties,
  onClose,
  onChanged,
  onError,
}: {
  instance: string;
  role: Role;
  synchronizers: readonly string[];
  parties: PartyRef[];
  onClose: () => void;
  onChanged: () => void;
  onError: (e: unknown) => void;
}) {
  const [alias, setAlias] = useState("");
  const [busy, setBusy] = useState(false);
  const [picked, setPicked] = useState<string[]>(() =>
    synchronizers.includes("global") ? ["global"] : synchronizers.slice(0, 1),
  );
  const chooseSynchronizer = synchronizers.length > 1;
  const showSynchronizer = chooseSynchronizer || parties.some((p) => p.synchronizers?.length);
  const togglePicked = (s: string) =>
    setPicked((cur) => (cur.includes(s) ? cur.filter((x) => x !== s) : synchronizers.filter((x) => x === s || cur.includes(x))));

  async function add(e: React.FormEvent) {
    e.preventDefault();
    if (!alias.trim()) return;
    setBusy(true);
    try {
      await createParty(instance, alias.trim(), role, chooseSynchronizer ? picked : []);
      setAlias("");
      onChanged();
    } catch (err) {
      onError(err);
    } finally {
      setBusy(false);
    }
  }

  async function remove(a: string) {
    setBusy(true);
    try {
      await removeParty(instance, a);
      onChanged();
    } catch (err) {
      onError(err);
    } finally {
      setBusy(false);
    }
  }

  return (
    <ModalShell title="Parties" onClose={onClose} width={showSynchronizer ? 640 : 480}>
      <p style={{ color: W.dim, fontSize: fs.lead, marginTop: 0 }}>
        On LocalNet you own every party. Name one here and use the alias anywhere
        a party is accepted — it appears in the matrix and activity automatically.
      </p>
      <table style={{ width: "100%", borderCollapse: "collapse", fontSize: fs.data, marginBottom: 12 }}>
        <thead>
          <tr style={{ color: W.dim, textAlign: "left" }}>
            <th style={th}>ALIAS</th>
            <th style={th}>PARTY ID</th>
            <th style={th}>ROLE</th>
            {showSynchronizer && <th style={th}>SYNCHRONIZERS</th>}
            <th style={th}></th>
          </tr>
        </thead>
        <tbody>
          {parties.map((p) => (
            <tr key={p.alias}>
              <td style={{ ...td, fontWeight: 600 }}>{p.alias}</td>
              <td style={td}>
                {p.party_id ? (
                  <span style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
                    <MonoId value={p.party_id} size={11} color={W.dim} />
                    <CopyPartyId partyId={p.party_id} label={`Copy party id for ${p.alias}`} />
                  </span>
                ) : (
                  <span style={{ color: W.faint }}>·</span>
                )}
              </td>
              <td style={{ ...td, color: W.dim }}>{p.role}</td>
              {showSynchronizer && <td style={{ ...td, color: W.dim }}>{p.synchronizers?.join(", ") ?? ""}</td>}
              <td style={{ ...td, textAlign: "right" }}>
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={busy}
                  onClick={() => remove(p.alias)}
                  title="Forget this alias (the on-ledger party persists)"
                >
                  forget
                </Button>
              </td>
            </tr>
          ))}
          {parties.length === 0 && (
            <tr><td colSpan={showSynchronizer ? 5 : 4} style={{ ...td, color: W.dim }}>No parties registered yet.</td></tr>
          )}
        </tbody>
      </table>
      <form onSubmit={add} style={{ display: "flex", flexWrap: "wrap", gap: 8 }}>
        <input
          value={alias}
          onChange={(e) => setAlias(e.target.value)}
          placeholder="new alias (e.g. bob)"
          style={{ flex: 1, background: W.bg, border: `1px solid ${W.border}`, borderRadius: 2, padding: "8px 10px", color: W.text, fontSize: fs.data }}
        />
        {chooseSynchronizer && (
          <fieldset
            aria-label="Synchronizers"
            style={{ display: "flex", alignItems: "center", gap: 10, margin: 0, padding: "0 4px", border: "none", color: W.dim, fontSize: fs.data }}
          >
            {synchronizers.map((s) => (
              <label key={s} style={{ display: "inline-flex", alignItems: "center", gap: 4, cursor: "pointer" }}>
                <input type="checkbox" checked={picked.includes(s)} onChange={() => togglePicked(s)} />
                {s}
              </label>
            ))}
          </fieldset>
        )}
        <Button
          variant="primary"
          size="md"
          type="submit"
          icon={<IcPlus />}
          disabled={busy || !alias.trim() || (chooseSynchronizer && picked.length === 0)}
        >
          {busy ? "…" : "Allocate"}
        </Button>
      </form>
    </ModalShell>
  );
}

function CreateTokenModal({
  instance,
  role,
  parties,
  onPartiesChanged,
  onClose,
  onCreated,
}: {
  instance: string;
  role: Role;
  parties: PartyRef[];
  onPartiesChanged?: () => void;
  onClose: () => void;
  onCreated: (ref: TokenRef) => void;
}) {
  const [name, setName] = useState("");
  const [symbol, setSymbol] = useState("");
  const [decimals, setDecimals] = useState(6);
  const [initialSupply, setInitialSupply] = useState("");
  const [issuer, setIssuer] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  async function onSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!issuer) {
      setErr("pick or create an issuer party");
      return;
    }
    setBusy(true);
    try {
      const ref = await createToken(instance, {
        name, symbol, decimals, initial_supply: initialSupply, issuer,
      }, role);
      onCreated(ref);
    } catch (e) {
      setErr(createErrorText(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <ModalShell title="Create V2 instrument" onClose={onClose}>
      <form onSubmit={onSubmit} style={{ display: "grid", gap: 8 }}>
        <Field label="Name"><input value={name} onChange={(e) => setName(e.target.value)} style={input} required /></Field>
        <Field label="Symbol"><input value={symbol} onChange={(e) => setSymbol(e.target.value)} style={input} required /></Field>
        <Field label="Decimals">
          <input type="number" min={0} max={18} value={decimals} onChange={(e) => setDecimals(Number(e.target.value))} style={input} />
        </Field>
        <Field label="Initial supply"><input value={initialSupply} onChange={(e) => setInitialSupply(e.target.value)} style={input} required /></Field>
        <Field label="Issuer party">
          <PartyPicker
            instance={instance}
            role={role}
            parties={parties}
            value={issuer}
            onChange={setIssuer}
            onPartiesChanged={onPartiesChanged}
            placeholder="Select issuer party"
          />
        </Field>
        {err && <div role="alert" style={{ color: W.err, fontSize: fs.meta }}>{err}</div>}
        <div style={{ display: "flex", justifyContent: "flex-end", gap: 6 }}>
          <Button variant="ghost" size="md" onClick={onClose}>Cancel</Button>
          <Button variant="primary" size="md" type="submit" disabled={busy}>{busy ? "Creating…" : "Create"}</Button>
        </div>
      </form>
    </ModalShell>
  );
}

function ActionModal({
  title,
  fields,
  instance,
  role,
  parties,
  onPartiesChanged,
  initial,
  onClose,
  submit,
  onDone,
  onError,
}: {
  title: string;
  fields: { label: string; key: string; optional?: boolean; party?: boolean }[];
  instance: string;
  role: Role;
  parties: PartyRef[];
  onPartiesChanged?: () => void;
  initial?: Record<string, string>;
  onClose: () => void;
  submit: (values: Record<string, string>) => Promise<void>;
  onDone: () => void;
  onError: (e: unknown) => void;
}) {
  const [values, setValues] = useState<Record<string, string>>(initial ?? {});
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  async function onSubmit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    try {
      await submit(values);
      onDone();
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "failed");
      onError(e);
    } finally {
      setBusy(false);
    }
  }
  return (
    <ModalShell title={title} onClose={onClose}>
      <form onSubmit={onSubmit} style={{ display: "grid", gap: 8 }}>
        {fields.map((f) => (
          <Field key={f.key} label={f.label}>
            {f.party ? (
              <PartyPicker
                instance={instance}
                role={role}
                parties={parties}
                value={values[f.key] ?? ""}
                onChange={(v) => setValues((vv) => ({ ...vv, [f.key]: v }))}
                onPartiesChanged={onPartiesChanged}
                placeholder={f.optional ? "Select party (optional)" : "Select party"}
              />
            ) : (
              <input
                value={values[f.key] ?? ""}
                onChange={(e) => setValues((v) => ({ ...v, [f.key]: e.target.value }))}
                style={input}
                required={!f.optional}
              />
            )}
          </Field>
        ))}
        {err && <div role="alert" style={{ color: W.err, fontSize: fs.meta }}>{err}</div>}
        <div style={{ display: "flex", justifyContent: "flex-end", gap: 6 }}>
          <Button variant="ghost" size="md" onClick={onClose}>Cancel</Button>
          <Button variant="primary" size="md" type="submit" disabled={busy}>{busy ? "Submitting…" : "Submit"}</Button>
        </div>
      </form>
    </ModalShell>
  );
}

// Alias-aware party selector: pick a registered alias, create one inline,
// or type a raw id. Always emits the resolved party_id.
function PartyPicker({
  instance,
  parties,
  value,
  onChange,
  role = "app-provider",
  onPartiesChanged,
  placeholder = "Select party",
}: {
  instance: string;
  parties: PartyRef[];
  value: string;
  onChange: (partyId: string) => void;
  role?: string;
  onPartiesChanged?: () => void;
  placeholder?: string;
}) {
  const [mode, setMode] = useState<"select" | "create" | "raw">("select");
  const [newAlias, setNewAlias] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  // Locally-created parties show instantly, before the parent's refetch lands.
  const [extra, setExtra] = useState<PartyRef[]>([]);

  const all = useMemo(() => {
    const seen = new Set(parties.map((p) => p.party_id));
    return [...parties, ...extra.filter((e) => !seen.has(e.party_id))];
  }, [parties, extra]);
  const known = all.some((p) => p.party_id === value);

  async function createNew() {
    const a = newAlias.trim();
    if (!a) return;
    setBusy(true);
    setErr(null);
    try {
      const ref = await createParty(instance, a, role);
      setExtra((x) => [...x, ref]);
      onChange(ref.party_id);
      onPartiesChanged?.();
      setNewAlias("");
      setMode("select");
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "could not create party");
    } finally {
      setBusy(false);
    }
  }

  if (mode === "create") {
    return (
      <div style={{ display: "grid", gap: 6, minWidth: 0, width: "100%" }}>
        <div style={{ display: "flex", gap: 6, minWidth: 0 }}>
          <input
            autoFocus
            value={newAlias}
            onChange={(e) => setNewAlias(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                void createNew();
              }
            }}
            placeholder="new alias (e.g. bob)"
            style={{ ...input, flex: 1, width: "auto", minWidth: 0 }}
          />
          <Button
            variant="secondary"
            size="sm"
            disabled={busy || !newAlias.trim()}
            onClick={() => void createNew()}
          >
            {busy ? "…" : "Create"}
          </Button>
        </div>
        {err && <span role="alert" style={{ color: W.err, fontSize: fs.label }}>{err}</span>}
        <Button
          variant="ghost"
          size="sm"
          onClick={() => { setMode("select"); setErr(null); }}
          style={{ justifySelf: "start" }}
        >
          back to list
        </Button>
      </div>
    );
  }

  if (mode === "raw" || (value !== "" && !known)) {
    return (
      <div style={{ display: "grid", gap: 4, minWidth: 0, width: "100%" }}>
        <input
          value={value}
          onChange={(e) => onChange(e.target.value)}
          placeholder="party id (alias::fingerprint)"
          style={{ ...input, fontFamily: wMono, fontSize: fs.meta }}
        />
        {all.length > 0 && (
          <Button
            variant="ghost"
            size="sm"
            onClick={() => { onChange(""); setMode("select"); }}
            style={{ justifySelf: "start" }}
          >
            pick a registered party
          </Button>
        )}
      </div>
    );
  }

  return (
    <div style={{ display: "flex", gap: 6, alignItems: "center", minWidth: 0, width: "100%" }}>
      <select
        value={value}
        onChange={(e) => {
          const v = e.target.value;
          if (v === "__create__") { setMode("create"); return; }
          if (v === "__raw__") { setMode("raw"); onChange(""); return; }
          onChange(v);
        }}
        style={{ ...input, cursor: "pointer", flex: 1, width: "auto", minWidth: 0 }}
      >
        <option value="">{placeholder}</option>
        {all.map((p) => (
          <option key={p.party_id} value={p.party_id}>
            {p.alias} · {shortParty(p.party_id)}
          </option>
        ))}
        <option value="__create__">＋ create new party…</option>
        <option value="__raw__">↳ enter raw party id…</option>
      </select>
      {/* Copy the full selected party id — the value a user pastes into
          another target field. Only shown once a real party is chosen. */}
      {value !== "" && known && <CopyPartyId partyId={value} />}
    </div>
  );
}

function ModalShell({
  title,
  onClose,
  width = 480,
  children,
}: {
  title: string;
  onClose: () => void;
  width?: number;
  children: React.ReactNode;
}) {
  return (
    <div role="dialog" aria-label={title} style={{
      position: "fixed", inset: 0, background: "rgba(0,0,0,0.45)",
      display: "grid", placeItems: "center", zIndex: 50, padding: 16,
    }}>
      <div style={{
        background: W.surface, border: `1px solid ${W.border}`,
        borderRadius: 8, padding: 18, width, maxWidth: "100%",
        maxHeight: "90vh", overflow: "auto", minWidth: 0,
      }}>
        <div style={{ display: "flex", alignItems: "center", marginBottom: 12, gap: 8, minWidth: 0 }}>
          <h3 style={{ color: W.text, margin: 0, fontSize: fs.strong, minWidth: 0, overflowWrap: "anywhere" }}>{title}</h3>
          <Button
            variant="ghost"
            size="sm"
            icon={<IcX />}
            aria-label="close"
            onClick={onClose}
            style={{ marginLeft: "auto", flexShrink: 0 }}
          />
        </div>
        {children}
      </div>
    </div>
  );
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <label style={{ display: "grid", gap: 4, minWidth: 0 }}>
      <span style={{ color: W.dim, fontSize: fs.label }}>{label}</span>
      {children}
    </label>
  );
}

const input: React.CSSProperties = {
  width: "100%",
  maxWidth: "100%",
  background: W.surface2, color: W.text, border: `1px solid ${W.border}`,
  borderRadius: 2, padding: "6px 8px", fontSize: fs.data,
};
const th: React.CSSProperties = { ...tableCaps, padding: "6px 10px", borderBottom: `1px solid ${W.border}`, fontSize: fs.label };
const td: React.CSSProperties = { padding: "6px 10px", borderBottom: `1px solid ${W.border}`, color: W.text };
const thNum: React.CSSProperties = { ...th, textAlign: "right" };
const tdNum: React.CSSProperties = { ...td, textAlign: "right", fontFamily: wMono, fontVariantNumeric: "tabular-nums" };

function notice(tone: "ok" | "warn" | "err"): React.CSSProperties {
  const c = tone === "ok" ? W.ok : tone === "warn" ? W.warn : W.err;
  return {
    background: tint(c, 10), color: c, border: `1px solid ${tint(c, 40)}`,
    borderRadius: R.control, padding: "8px 12px", fontSize: fs.meta,
  };
}
