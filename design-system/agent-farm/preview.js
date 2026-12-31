/* Agent Farm Design System Preview Script
 * Strict 'self' CSP compliant — external script, zero inline handlers.
 */

(() => {
  const root = document.documentElement;
  const themeBtn = document.getElementById('themeToggle');
  const announcer = document.getElementById('statusAnnouncer');
  const toastEl = document.getElementById('previewToast');
  const toastTextEl = document.getElementById('previewToastText');
  const toastCloseBtn = document.getElementById('toastCloseBtn');
  const consoleFrame = document.getElementById('consoleFrame');
  const inspectorBackdrop = document.getElementById('inspectorBackdrop');
  const tableWrap = document.querySelector('.table-wrap');
  const sidebarToggleBtn = document.getElementById('sidebarToggle');
  const closeInspectorBtn = document.getElementById('closeInspector');
  const searchTrigger = document.getElementById('searchTrigger');
  const tableFilterInput = document.getElementById('tableFilter');
  const phaseSelect = document.getElementById('phaseSelect');
  const filterButtons = Array.from(document.querySelectorAll('[data-phase-filter]'));
  const tableRows = Array.from(document.querySelectorAll('tbody tr[data-sandbox-id]'));
  const navItems = Array.from(document.querySelectorAll('.sidebar .nav-item'));
  const newSandboxBtn = document.getElementById('newSandboxBtn');
  const emptyFilterRow = document.getElementById('emptyFilterRow');
  const clearFiltersTableBtn = document.getElementById('clearFiltersTable');
  const clearFiltersDemoBtn = document.getElementById('clearFiltersDemo');
  const remediationBtn = document.getElementById('inspectorRemediation');
  const mintTokenBtn = document.getElementById('mintTokenBtn');
  const tokenPreviewBox = document.getElementById('tokenPreviewBox');
  const tokenPreviewCountdown = document.getElementById('tokenPreviewCountdown');
  const tokenHelperText = document.getElementById('tokenHelperText');
  const otelLink = document.getElementById('otelLink');
  const actionMenu = document.getElementById('rowActionMenu');
  const menuConnectItem = document.getElementById('menuConnectItem');
  const menuToggleModeItem = document.getElementById('menuToggleModeItem');
  const deleteConfirmInput = document.getElementById('deleteConfirmInput');
  const confirmDeleteBtn = document.getElementById('confirmDeleteBtn');

  const FULL_NS = 'u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d';

  const SANDBOXES = {
    'ml-eval': {
      id: 'ml-eval',
      scopedRef: 'alex/ml-eval',
      namespace: FULL_NS,
      phase: 'failed',
      requestId: 'req_7f3c9a1e2b4d6f80',
      gatewayKey: 'agw-sbx-9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d',
      resources: '4 CPU · 8Gi · Retain',
      diagnosisTitle: 'Compute/PVC quota exhausted (QuotaExceeded)',
      diagnosisBody: 'Namespace memory/PVC ResourceQuota blocked upstream Sandbox creation while legacy-etl finalizer holds capacity (up to 5 min).',
      remediationLabel: 'Show Idle & Terminating',
      remediationFilter: 'idle',
      alertClass: 'diag-alert',
      conditions: [
        { label: 'User namespace ready', reason: 'NamespaceReady · Created', status: 'True', time: '3d ago', cls: 'text-ready' },
        { label: 'Profile contract valid', reason: 'ProfileValid · ContractSatisfied', status: 'True', time: '6m ago', cls: 'text-ready' },
        { label: 'MCP credentials synced', reason: 'CredentialsSynced · ExternalSecretReady', status: 'True', time: '5m ago', cls: 'text-ready' },
        { label: 'LLM gateway key issued', reason: 'GatewayKeyReady · KeyIssued', status: 'True', time: '5m ago', cls: 'text-ready' },
        { label: 'Presets bundle synced', reason: 'PresetsReady · ConfigMapReady', status: 'True', time: '5m ago', cls: 'text-ready' },
        { label: 'Upstream Sandbox pod blocked', reason: 'Ready · QuotaExceeded (retry 2)', status: 'False', time: '1m ago', cls: 'text-failed' }
      ],
      tokenDisabled: true,
      tokenHelper: 'Requires Ready phase · calls MintToken(port=0) for sandbox session cookie'
    },
    'payments-api': {
      id: 'payments-api',
      scopedRef: 'alex/payments-api',
      namespace: FULL_NS,
      phase: 'ready',
      requestId: 'req_4c1d88a0f3b9e201',
      gatewayKey: 'agw-sbx-3e1c4a908d22f107a8b3e1920c4d5e6f',
      resources: '4 CPU · 8Gi · Recreate',
      diagnosisTitle: '',
      diagnosisBody: '',
      remediationLabel: '',
      remediationFilter: '',
      alertClass: '',
      conditions: [
        { label: 'User namespace ready', reason: 'NamespaceReady · Created', status: 'True', time: '3d ago', cls: 'text-ready' },
        { label: 'Profile contract valid', reason: 'ProfileValid · ContractSatisfied', status: 'True', time: '10h ago', cls: 'text-ready' },
        { label: 'MCP credentials synced', reason: 'CredentialsSynced · ExternalSecretReady', status: 'True', time: '10h ago', cls: 'text-ready' },
        { label: 'LLM gateway key issued', reason: 'GatewayKeyReady · KeyIssued', status: 'True', time: '10h ago', cls: 'text-ready' },
        { label: 'Presets bundle synced', reason: 'PresetsReady · ConfigMapReady', status: 'True', time: '10h ago', cls: 'text-ready' },
        { label: 'Sandbox ready (URL port 7681)', reason: 'Ready · SandboxReady', status: 'True', time: '10h ago', cls: 'text-ready' }
      ],
      tokenDisabled: false,
      tokenHelper: 'In-memory only · cleared on reload · calls MintToken(port=0) for ?token= cookie bootstrap'
    },
    'k8s-upgrade': {
      id: 'k8s-upgrade',
      scopedRef: 'alex/k8s-upgrade',
      namespace: FULL_NS,
      phase: 'provisioning',
      requestId: 'req_91f02a8c4e1209ab',
      gatewayKey: 'Pending (waits on credentials)',
      resources: '4 CPU · 8Gi · Recreate',
      diagnosisTitle: 'Reconciling gen 2 (observed 1)',
      diagnosisBody: 'Waiting on ExternalSecret sync before issuing GatewayKey (Step 4 → Step 5). Polling every 3s.',
      remediationLabel: 'Show Provisioning Only',
      remediationFilter: 'provisioning',
      alertClass: 'diag-alert diag-alert-info',
      conditions: [
        { label: 'User namespace ready', reason: 'NamespaceReady · Created', status: 'True', time: '3d ago', cls: 'text-ready' },
        { label: 'Profile contract valid', reason: 'ProfileValid · ContractSatisfied', status: 'True', time: '40s ago', cls: 'text-ready' },
        { label: 'Syncing MCP credentials', reason: 'CredentialsSynced · Pending (retry 1)', status: 'Unknown', time: '12s ago', cls: 'text-provisioning' },
        { label: 'Waiting to issue GatewayKey', reason: 'GatewayKeyReady · WaitingOnCredentials', status: 'False', time: '12s ago', cls: 'muted' },
        { label: 'Presets bundle pending', reason: 'PresetsReady · WaitingOnDependencies', status: 'False', time: '12s ago', cls: 'muted' },
        { label: 'Waiting for sandbox pod', reason: 'Ready · Provisioning', status: 'False', time: '12s ago', cls: 'text-provisioning' }
      ],
      tokenDisabled: true,
      tokenHelper: 'Requires Ready phase · token minting unlocks once sandbox is ready'
    },
    'docs-search': {
      id: 'docs-search',
      scopedRef: 'alex/docs-search',
      namespace: FULL_NS,
      phase: 'suspended',
      requestId: 'req_44d81b20a9f177c2',
      gatewayKey: 'agw-sbx-1a0d55e8b219c0447f8a91b2c3d4e5f6',
      resources: '2 CPU · 4Gi · Recreate',
      diagnosisTitle: '',
      diagnosisBody: '',
      remediationLabel: '',
      remediationFilter: '',
      alertClass: '',
      conditions: [
        { label: 'User namespace ready', reason: 'NamespaceReady · Created', status: 'True', time: '3d ago', cls: 'text-ready' },
        { label: 'Profile contract valid', reason: 'ProfileValid · ContractSatisfied', status: 'True', time: '1d ago', cls: 'text-ready' },
        { label: 'MCP credentials synced', reason: 'CredentialsSynced · ExternalSecretReady', status: 'True', time: '1d ago', cls: 'text-ready' },
        { label: 'LLM gateway key issued', reason: 'GatewayKeyReady · KeyIssued', status: 'True', time: '1d ago', cls: 'text-ready' },
        { label: 'Presets bundle synced', reason: 'PresetsReady · ConfigMapReady', status: 'True', time: '1d ago', cls: 'text-ready' },
        { label: 'Operating mode suspended', reason: 'Ready · Suspended (workspace retained)', status: 'False', time: '4h ago', cls: 'muted' }
      ],
      tokenDisabled: true,
      tokenHelper: 'Resume sandbox to mint an in-memory browser session token'
    },
    'legacy-etl': {
      id: 'legacy-etl',
      scopedRef: 'alex/legacy-etl',
      namespace: FULL_NS,
      phase: 'terminating',
      requestId: 'req_8b00e4d211c930f4',
      gatewayKey: 'agw-sbx-8f12c904e31a00bc9912ab34cd56ef78 (deleting)',
      resources: 'Finalizer cleanup · ~1m left',
      diagnosisTitle: 'Terminating — holds 1 quota slot',
      diagnosisBody: 'Finalizer cleanup: GatewayKey → presets ConfigMap & legacy-etl-mcp ExternalSecret → upstream Sandbox (bounded 5m timeout).',
      remediationLabel: '',
      remediationFilter: '',
      alertClass: 'diag-alert diag-alert-info',
      conditions: [
        { label: 'Deletion in progress', reason: 'Ready · Terminating (finalizers running)', status: 'False', time: '3m ago', cls: 'text-terminating' }
      ],
      tokenDisabled: true,
      tokenHelper: 'Unavailable while terminating'
    }
  };

  let activeSandboxId = 'ml-eval';
  let activePhase = 'all';
  let lastTriggerEl = null;
  let tokenTimer = null;
  let announceTimer = null;
  let toastTimer = null;
  let menuAnchorBtn = null;
  let menuSandboxId = null;

  function announce(message, showVisibleToast, options) {
    const opts = options || {};
    if (announcer) {
      if (announceTimer) window.clearTimeout(announceTimer);
      announcer.textContent = '';
      announceTimer = window.setTimeout(() => {
        announcer.textContent = message;
      }, 25);
    }
    if (showVisibleToast && toastEl && toastTextEl) {
      if (toastTimer) window.clearTimeout(toastTimer);
      toastTextEl.textContent = message;
      toastEl.classList.toggle('preview-toast-error', opts.tone === 'error');
      if (toastCloseBtn) toastCloseBtn.hidden = !opts.persist;
      toastEl.hidden = false;
      if (!opts.persist) {
        toastTimer = window.setTimeout(() => {
          toastEl.hidden = true;
        }, 2600);
      }
    }
  }

  if (toastCloseBtn) {
    toastCloseBtn.addEventListener('click', () => {
      if (toastEl) toastEl.hidden = true;
    });
  }

  function syncSidebarToggle() {
    if (!sidebarToggleBtn) return;
    const isExpanded = consoleFrame.classList.contains('sidebar-expanded');
    sidebarToggleBtn.setAttribute('aria-expanded', String(isExpanded));
  }

  function syncBackdrop() {
    if (!inspectorBackdrop) return;
    inspectorBackdrop.hidden = consoleFrame.classList.contains('inspector-closed');
  }

  if (inspectorBackdrop) {
    inspectorBackdrop.addEventListener('click', () => closeInspector(true));
  }

  function getEnabledMenuItems() {
    if (!actionMenu) return [];
    return Array.from(actionMenu.querySelectorAll('[role="menuitem"]:not(:disabled)'));
  }

  function closeActionMenu(restoreFocus) {
    if (!actionMenu || actionMenu.hidden) return;
    const anchor = menuAnchorBtn;
    actionMenu.hidden = true;
    menuAnchorBtn = null;
    menuSandboxId = null;
    if (anchor) {
      anchor.setAttribute('aria-expanded', 'false');
      if (restoreFocus) anchor.focus();
    }
  }

  function openActionMenu(anchorBtn, sandboxId) {
    if (!actionMenu) return;
    if (!actionMenu.hidden && menuAnchorBtn === anchorBtn) {
      closeActionMenu(true);
      return;
    }
    closeActionMenu(false);
    const data = SANDBOXES[sandboxId];
    const phase = data?.phase || '';

    menuAnchorBtn = anchorBtn;
    menuSandboxId = sandboxId;
    anchorBtn.setAttribute('aria-expanded', 'true');
    actionMenu.setAttribute('aria-label', `Actions for ${sandboxId}`);

    if (menuConnectItem) {
      menuConnectItem.disabled = phase !== 'ready';
    }
    if (menuToggleModeItem) {
      if (phase === 'suspended') {
        menuToggleModeItem.textContent = 'Resume';
        menuToggleModeItem.disabled = false;
      } else {
        menuToggleModeItem.textContent = 'Suspend';
        menuToggleModeItem.disabled = phase !== 'ready' && phase !== 'provisioning';
      }
    }

    const rect = anchorBtn.getBoundingClientRect();
    actionMenu.hidden = false;
    const menuWidth = actionMenu.offsetWidth || 180;
    const left = Math.max(8, Math.min(window.innerWidth - menuWidth - 8, rect.right - menuWidth));
    const top = Math.max(8, Math.min(window.innerHeight - actionMenu.offsetHeight - 8, rect.bottom + 4));
    actionMenu.style.left = `${left}px`;
    actionMenu.style.top = `${top}px`;

    const enabled = getEnabledMenuItems();
    if (enabled[0]) enabled[0].focus();
  }

  if (actionMenu) {
    actionMenu.addEventListener('keydown', (e) => {
      const items = getEnabledMenuItems();
      if (!items.length) return;
      const idx = items.indexOf(document.activeElement);
      if (e.key === 'ArrowDown') {
        e.preventDefault();
        items[(idx + 1) % items.length].focus();
      } else if (e.key === 'ArrowUp') {
        e.preventDefault();
        items[(idx - 1 + items.length) % items.length].focus();
      } else if (e.key === 'Home') {
        e.preventDefault();
        items[0].focus();
      } else if (e.key === 'End') {
        e.preventDefault();
        items[items.length - 1].focus();
      } else if (e.key === 'Tab') {
        closeActionMenu(false);
      }
    });
  }

  window.addEventListener('scroll', () => closeActionMenu(false), { passive: true });
  window.addEventListener('resize', () => closeActionMenu(false), { passive: true });
  if (tableWrap) {
    tableWrap.addEventListener('scroll', () => closeActionMenu(false), { passive: true });
  }

  // Theme initialization & toggle (dynamic label without conflicting aria-pressed)
  function syncThemeButton() {
    const isDark = root.classList.contains('dark') ||
      (!root.classList.contains('light') && window.matchMedia('(prefers-color-scheme: dark)').matches);
    themeBtn.textContent = isDark ? 'Switch to Light' : 'Switch to Dark';
  }

  syncThemeButton();

  themeBtn.addEventListener('click', () => {
    const currentlyDark = root.classList.contains('dark') ||
      (!root.classList.contains('light') && window.matchMedia('(prefers-color-scheme: dark)').matches);
    root.classList.toggle('dark', !currentlyDark);
    root.classList.toggle('light', currentlyDark);
    syncThemeButton();
    announce(!currentlyDark ? 'Dark mode enabled' : 'Light mode enabled', false);
  });

  function clearTokenPreview() {
    if (tokenTimer) {
      window.clearInterval(tokenTimer);
      tokenTimer = null;
    }
    if (tokenPreviewBox) {
      tokenPreviewBox.hidden = true;
      tokenPreviewBox.classList.remove('token-preview-expired');
    }
  }

  // Manual sidebar rail expand/collapse toggle (works whether Inspector is open or closed)
  if (sidebarToggleBtn) {
    sidebarToggleBtn.addEventListener('click', () => {
      const expanded = consoleFrame.classList.toggle('sidebar-expanded');
      syncSidebarToggle();
      announce(expanded ? 'Sidebar expanded' : 'Sidebar collapsed to icon rail', false);
    });
  }
  syncSidebarToggle();
  syncBackdrop();

  navItems.forEach((btn) => {
    btn.addEventListener('click', () => {
      navItems.forEach((item) => item.removeAttribute('aria-current'));
      btn.setAttribute('aria-current', 'page');
      const label = btn.getAttribute('aria-label') || btn.textContent.trim();
      announce(`Previewing navigation item: ${label}`, true);
    });
  });

  if (newSandboxBtn) {
    newSandboxBtn.addEventListener('click', () => {
      announce('Opening /new Create Sandbox flow', true);
    });
  }

  // Render Inspector for selected sandbox
  function renderInspector(id, triggerEl) {
    const data = SANDBOXES[id];
    if (!data) return;

    activeSandboxId = id;
    if (triggerEl) lastTriggerEl = triggerEl;
    clearTokenPreview();

    consoleFrame.classList.remove('inspector-closed');
    consoleFrame.classList.remove('sidebar-expanded');
    syncSidebarToggle();
    syncBackdrop();
    document.getElementById('inspectorTitle').textContent = data.id;
    document.getElementById('inspectorScopedRef').textContent = data.scopedRef;
    document.getElementById('inspectorNamespace').textContent = data.namespace;
    document.getElementById('inspectorRequestId').textContent = data.requestId;
    document.getElementById('inspectorGatewayKey').textContent = data.gatewayKey;
    document.getElementById('inspectorResources').textContent = data.resources;

    if (otelLink) {
      otelLink.setAttribute('aria-label', `Open OpenTelemetry trace for ${data.requestId}`);
    }

    const copyRefBtn = document.getElementById('copyScopedRef');
    const copyReqBtn = document.getElementById('copyRequestId');
    copyRefBtn.dataset.copyValue = data.scopedRef;
    copyRefBtn.setAttribute('aria-label', `Copy scoped reference ${data.scopedRef}`);
    copyReqBtn.dataset.copyValue = data.requestId;
    copyReqBtn.setAttribute('aria-label', `Copy request ID ${data.requestId}`);
    resetCopyButton(copyRefBtn);
    resetCopyButton(copyReqBtn);

    const alertBox = document.getElementById('inspectorAlert');
    if (data.diagnosisTitle) {
      alertBox.hidden = false;
      alertBox.className = data.alertClass;
      document.getElementById('inspectorAlertTitle').textContent = data.diagnosisTitle;
      document.getElementById('inspectorAlertBody').textContent = data.diagnosisBody;
      if (data.remediationLabel) {
        remediationBtn.hidden = false;
        remediationBtn.textContent = data.remediationLabel;
        remediationBtn.dataset.targetFilter = data.remediationFilter;
      } else {
        remediationBtn.hidden = true;
      }
    } else {
      alertBox.hidden = true;
      remediationBtn.hidden = true;
    }

    const condList = document.getElementById('inspectorConditions');
    condList.replaceChildren();
    data.conditions.forEach((c) => {
      const li = document.createElement('li');
      li.className = 'cond-row';
      const left = document.createElement('div');
      left.className = 'cond-main';
      const label = document.createElement('span');
      label.className = 'cond-label';
      label.textContent = c.label;
      const reason = document.createElement('span');
      reason.className = 'cond-reason';
      reason.textContent = c.reason;
      left.append(label, reason);

      const right = document.createElement('div');
      right.className = 'cond-meta';
      const status = document.createElement('span');
      status.className = `mono ${c.cls}`;
      status.textContent = c.status;
      const time = document.createElement('span');
      time.className = 'cond-time tabular';
      time.textContent = c.time;
      right.append(status, time);

      li.append(left, right);
      condList.append(li);
    });

    mintTokenBtn.disabled = data.tokenDisabled;
    if (tokenHelperText) tokenHelperText.textContent = data.tokenHelper;

    tableRows.forEach((row) => {
      const isSelected = row.dataset.sandboxId === id;
      row.setAttribute('data-selected', String(isSelected));
      const selectBtn = row.querySelector('.sandbox-select-btn');
      if (selectBtn) selectBtn.setAttribute('aria-pressed', String(isSelected));
    });
    announce(`Inspecting sandbox ${data.id}`, false);
  }

  function closeInspector(restoreFocus) {
    const inspector = document.getElementById('sandboxInspector');
    const focusWasInside = inspector && inspector.contains(document.activeElement);
    consoleFrame.classList.add('inspector-closed');
    consoleFrame.classList.add('sidebar-expanded');
    syncSidebarToggle();
    syncBackdrop();
    clearTokenPreview();

    tableRows.forEach((row) => {
      row.setAttribute('data-selected', 'false');
      const selectBtn = row.querySelector('.sandbox-select-btn');
      if (selectBtn) selectBtn.setAttribute('aria-pressed', 'false');
    });

    announce('Inspector closed', false);
    if (restoreFocus || focusWasInside) {
      if (lastTriggerEl && !lastTriggerEl.closest('tr')?.hidden) {
        lastTriggerEl.focus();
      } else {
        const firstVisibleBtn = document.querySelector('tbody tr[data-sandbox-id]:not([hidden]) .sandbox-select-btn');
        (firstVisibleBtn || tableFilterInput)?.focus();
      }
    }
  }

  // Row selection via native button + guarded pointer convenience click
  tableRows.forEach((row) => {
    const selectBtn = row.querySelector('.sandbox-select-btn');
    if (selectBtn) {
      selectBtn.addEventListener('click', () => {
        renderInspector(row.dataset.sandboxId, selectBtn);
      });
    }
    row.addEventListener('click', (e) => {
      if (e.target.closest('button, a, input')) return;
      renderInspector(row.dataset.sandboxId, selectBtn);
    });
  });

  // Row action buttons (distinct handlers + anchored overflow menu)
  document.querySelectorAll('[data-row-action]').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      const action = btn.dataset.rowAction;
      const id = btn.dataset.sandboxTarget;
      if (action === 'why') {
        renderInspector(id, btn);
      } else if (action === 'chat') {
        announce(`Opening chat workspace for ${id}`, true);
      } else if (action === 'resume') {
        announce(`Resuming ${id} (patching operatingMode to Running)`, true);
      } else if (action === 'more') {
        openActionMenu(btn, id);
      }
    });
  });

  if (actionMenu) {
    actionMenu.addEventListener('click', (e) => {
      const item = e.target.closest('[data-menu-command]');
      if (!item || item.disabled || !menuSandboxId) return;
      const cmd = item.dataset.menuCommand;
      const target = menuSandboxId;
      const trigger = menuAnchorBtn;
      const data = SANDBOXES[target];
      closeActionMenu(cmd !== 'inspect');
      if (cmd === 'inspect') {
        renderInspector(target, trigger);
      } else if (cmd === 'connect') {
        announce(`Opening Connect Clients guide for ${target}`, true);
      } else if (cmd === 'toggle-mode') {
        if (data?.phase === 'suspended') {
          announce(`Resuming ${target} (patching operatingMode to Running)`, true);
        } else {
          announce(`Suspending ${target} (workspace retained)`, true);
        }
      } else if (cmd === 'delete') {
        announce(`Opening Delete confirmation dialog for ${target}`, true);
      }
    });
  }

  document.addEventListener('click', (e) => {
    if (actionMenu && !actionMenu.hidden && !actionMenu.contains(e.target) && e.target !== menuAnchorBtn) {
      closeActionMenu(false);
    }
  });

  if (closeInspectorBtn) {
    closeInspectorBtn.addEventListener('click', () => closeInspector(true));
  }

  // Filtering (indexes full metadata including requestId, namespace, gatewayKey)
  function matchesPhaseFilter(rowPhase, filter) {
    if (filter === 'all') return true;
    if (filter === 'idle') return rowPhase === 'suspended' || rowPhase === 'terminating';
    return rowPhase === filter;
  }

  function setPhaseFilter(phase) {
    activePhase = phase;
    filterButtons.forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.phaseFilter === phase)));
    if (phaseSelect) {
      const inSelect = ['provisioning', 'suspended', 'terminating', 'idle'].includes(phase);
      phaseSelect.value = inSelect ? phase : '';
    }
    applyFilters();
  }

  function applyFilters() {
    const query = (tableFilterInput?.value || '').trim().toLowerCase();
    let visibleCount = 0;
    let firstVisibleRow = null;
    let activeRowHidden = false;

    tableRows.forEach((row) => {
      const id = row.dataset.sandboxId;
      const meta = SANDBOXES[id];
      const matchesPhase = matchesPhaseFilter(row.dataset.phase, activePhase);
      const searchable = [
        row.textContent,
        meta?.scopedRef,
        meta?.requestId,
        meta?.namespace,
        meta?.gatewayKey
      ].join(' ').toLowerCase();
      const matchesText = !query || searchable.includes(query);
      const show = matchesPhase && matchesText;
      row.hidden = !show;
      if (show) {
        visibleCount += 1;
        if (!firstVisibleRow) firstVisibleRow = row;
      } else if (id === activeSandboxId) {
        activeRowHidden = true;
      }
    });

    if (emptyFilterRow) emptyFilterRow.hidden = visibleCount > 0;

    if (activeRowHidden && !consoleFrame.classList.contains('inspector-closed')) {
      const inspectorHadFocus = document.getElementById('sandboxInspector')?.contains(document.activeElement);
      if (firstVisibleRow) {
        const nextBtn = firstVisibleRow.querySelector('.sandbox-select-btn');
        renderInspector(firstVisibleRow.dataset.sandboxId, nextBtn);
        if (inspectorHadFocus && closeInspectorBtn) closeInspectorBtn.focus();
      } else {
        closeInspector(false);
      }
    }

    const noun = visibleCount === 1 ? 'sandbox' : 'sandboxes';
    announce(`Showing ${visibleCount} ${noun}`, false);
  }

  function resetAllFilters() {
    if (tableFilterInput) tableFilterInput.value = '';
    setPhaseFilter('all');
  }

  filterButtons.forEach((btn) => {
    btn.addEventListener('click', () => setPhaseFilter(btn.dataset.phaseFilter));
  });

  if (phaseSelect) {
    phaseSelect.addEventListener('change', () => {
      setPhaseFilter(phaseSelect.value || 'all');
    });
  }

  if (tableFilterInput) {
    tableFilterInput.addEventListener('input', applyFilters);
  }

  if (searchTrigger && tableFilterInput) {
    searchTrigger.addEventListener('click', () => tableFilterInput.focus());
  }

  if (clearFiltersTableBtn) {
    clearFiltersTableBtn.addEventListener('click', () => {
      resetAllFilters();
      tableFilterInput?.focus();
    });
  }

  if (clearFiltersDemoBtn) {
    clearFiltersDemoBtn.addEventListener('click', () => {
      resetAllFilters();
      announce('All active filters cleared', true);
    });
  }

  if (remediationBtn) {
    remediationBtn.addEventListener('click', () => {
      if (tableFilterInput) tableFilterInput.value = '';
      const target = remediationBtn.dataset.targetFilter || 'idle';
      setPhaseFilter(target);
      const label = target === 'idle'
        ? 'Filtered to idle and terminating sandboxes'
        : `Filtered to ${target} sandboxes`;
      announce(label, true);
    });
  }

  // Ephemeral in-memory browser token demo on Ready sandboxes
  if (mintTokenBtn) {
    mintTokenBtn.addEventListener('click', () => {
      if (mintTokenBtn.disabled || !tokenPreviewBox) return;
      clearTokenPreview();
      let secondsLeft = 900;
      tokenPreviewBox.hidden = false;
      const updateCountdown = () => {
        if (!tokenPreviewCountdown) return;
        if (secondsLeft === 0) {
          tokenPreviewBox.classList.add('token-preview-expired');
          tokenPreviewCountdown.textContent = 'Expired — click Mint Browser Session Token to re-mint';
          announce('Browser session token expired; click Mint Browser Session Token to re-mint', false);
          if (tokenTimer) {
            window.clearInterval(tokenTimer);
            tokenTimer = null;
          }
          return;
        }
        const mins = Math.floor(secondsLeft / 60);
        const secs = String(secondsLeft % 60).padStart(2, '0');
        tokenPreviewCountdown.textContent = `Expires in ${mins}:${secs} · in-memory only`;
      };
      updateCountdown();
      tokenTimer = window.setInterval(() => {
        secondsLeft = Math.max(0, secondsLeft - 1);
        updateCountdown();
      }, 1000);
      announce(`Minted ephemeral browser session token for ${activeSandboxId}`, true);
    });
  }

  // Typed destructive confirmation demo in Section 3
  if (deleteConfirmInput && confirmDeleteBtn) {
    deleteConfirmInput.addEventListener('input', () => {
      confirmDeleteBtn.disabled = deleteConfirmInput.value.trim() !== 'ml-eval';
    });
    confirmDeleteBtn.addEventListener('click', () => {
      if (confirmDeleteBtn.disabled) return;
      announce('Confirmed deletion of ml-eval (dry-run preview only)', true);
    });
  }

  // Scoped keyboard shortcuts: Cmd/Ctrl+K focuses search; Esc dismisses menu -> search -> inspector (only inside console)
  document.addEventListener('keydown', (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      if (tableFilterInput) tableFilterInput.focus();
      return;
    }
    if (e.key !== 'Escape') return;

    if (actionMenu && !actionMenu.hidden) {
      e.preventDefault();
      closeActionMenu(true);
      return;
    }
    if (document.activeElement === tableFilterInput && tableFilterInput.value.length > 0) {
      tableFilterInput.value = '';
      applyFilters();
      return;
    }
    if (e.target && e.target.matches && e.target.matches('select, input, textarea')) {
      return;
    }
    if (!consoleFrame.classList.contains('inspector-closed') && consoleFrame.contains(document.activeElement)) {
      closeInspector(true);
    }
  });

  // Honest clipboard helper with race-safe timer reset and persistent error styling
  const copyTimers = new WeakMap();

  function resetCopyButton(btn) {
    const existing = copyTimers.get(btn);
    if (existing) window.clearTimeout(existing);
    btn.classList.remove('text-failed');
    btn.textContent = btn.dataset.defaultLabel || 'Copy';
  }

  document.querySelectorAll('[data-copy-value]').forEach((btn) => {
    btn.dataset.defaultLabel = btn.textContent.trim();
    btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      const val = btn.dataset.copyValue || '';
      const existing = copyTimers.get(btn);
      if (existing) window.clearTimeout(existing);
      btn.classList.remove('text-failed');
      try {
        if (!navigator.clipboard || !navigator.clipboard.writeText) {
          throw new Error('Clipboard API unavailable');
        }
        await navigator.clipboard.writeText(val);
        btn.textContent = 'Copied';
        announce(`Copied ${val}`, true);
        copyTimers.set(btn, window.setTimeout(() => {
          btn.textContent = btn.dataset.defaultLabel || 'Copy';
        }, 1500));
      } catch {
        btn.classList.add('text-failed');
        btn.textContent = 'Copy failed';
        announce(`Clipboard unavailable; select and copy ${val} manually`, true, { persist: true, tone: 'error' });
      }
    });
  });
})();
