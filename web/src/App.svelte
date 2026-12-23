<script>
  import { onMount } from 'svelte';
  import {
    createClient,
    createUser,
    deleteUser,
    deleteClient,
    getConfig,
    listClients,
    listClientTemplates,
    listUsers,
    resetUserPassword,
    rotateClientSecret,
    updateUser,
    updateClient,
    listGroups,
    saveGroup,
    deleteGroup,
    getAccess,
    updateAccess,
    getRestart,
    restartNow
  } from './api.js';
  import { renderMarkdown } from './markdown.js';

  const TABS = ['users', 'groups', 'access', 'clients'];
  const hashTab = typeof window !== 'undefined' ? window.location.hash.slice(1) : '';
  let activeTab = TABS.includes(hashTab) ? hashTab : 'users';
  let config = { usersFile: '', configFile: '' };
  let users = [];
  let clients = [];
  let clientTemplates = [];
  let selectedTemplateId = '';
  let selectedTemplate = null;
  let loading = true;
  let error = '';
  let notice = '';
  let generatedClientSecret = null;
  let generatedUserPassword = null;
  let editingUsername = '';
  let editingClientId = '';
  let darkMode = false;
  let groups = [];
  let access = { defaultPolicy: 'deny', rules: [] };
  let ruleRows = [];
  let editingGroup = '';
  let groupForm = { name: '', members: [] };
  const POLICIES = ['two_factor', 'one_factor', 'deny', 'bypass'];
  let restartStatus = { enabled: false, pending: false };
  let restartLost = false;
  let restarting = false;
  let now = Date.now();
  $: RESTART_HINT = restartStatus.enabled
    ? 'Authelia restarts in a few seconds to apply it.'
    : 'Restart Authelia to apply it.';
  $: restartIn = restartStatus.scheduledAt
    ? Math.max(0, Math.ceil((new Date(restartStatus.scheduledAt).getTime() - now) / 1000))
    : 0;

  async function pollRestart() {
    now = Date.now();
    try {
      const wasPending = restartStatus.pending || restarting;
      restartStatus = await getRestart();
      restartLost = false;
      if (wasPending && !restartStatus.pending && restartStatus.lastRestart) {
        notice = 'Authelia restarted, changes are active.';
      }
    } catch {
      // After a restart Authelia has forgotten the session, so forward auth redirects this request to the login.
      if (restartStatus.pending || restarting) {
        restartLost = true;
      }
    }
  }

  async function triggerRestart() {
    restarting = true;
    error = '';
    try {
      restartStatus = await restartNow();
      notice = 'Authelia restarted, changes are active.';
    } catch (err) {
      error = err.message;
    } finally {
      restarting = false;
    }
  }


  $: knownGroups = [...new Set([...groups.map((g) => g.name), ...splitList(userForm.groups)])].sort();

  let userForm = {
    username: '',
    displayName: '',
    email: '',
    groups: '',
    disabled: false
  };

  let clientForm = {
    clientId: '',
    clientName: '',
    public: false,
    redirectUris: '',
    scopes: 'openid, profile, email, groups',
    grantTypes: 'authorization_code',
    responseTypes: 'code',
    authorizationPolicy: 'two_factor',
    requirePkce: true,
    tokenEndpointAuthMethod: '',
    allowedGroups: [],
    extra: {}
  };

  $: if (typeof window !== 'undefined' && TABS.includes(activeTab)) {
    history.replaceState(null, '', `#${activeTab}`);
  }

  onMount(() => {
    pollRestart();
    const restartTimer = setInterval(() => {
      now = Date.now();
      if (restartStatus.pending || Date.now() % 10000 < 1000) {
        pollRestart();
      }
    }, 1000);
    initTheme();
    loadAll();
    return () => clearInterval(restartTimer);
  });

  function initTheme() {
    const storedTheme = window.localStorage.getItem('theme');
    darkMode = storedTheme
      ? storedTheme === 'dark'
      : window.matchMedia('(prefers-color-scheme: dark)').matches;
    applyTheme();
  }

  function toggleTheme() {
    darkMode = !darkMode;
    window.localStorage.setItem('theme', darkMode ? 'dark' : 'light');
    applyTheme();
  }

  function applyTheme() {
    document.documentElement.dataset.theme = darkMode ? 'dark' : 'light';
  }

  async function loadAll() {
    loading = true;
    error = '';
    try {
      [config, users, clients, clientTemplates, groups, access] = await Promise.all([
        getConfig(),
        listUsers(),
        listClients(),
        listClientTemplates(),
        listGroups(),
        getAccess()
      ]);
      ruleRows = access.rules.map(toRuleRow);
    } catch (err) {
      error = err.message;
    } finally {
      loading = false;
    }
  }

  async function submitUser() {
    error = '';
    notice = '';
    generatedUserPassword = null;
    try {
      const payload = userPayload();
      const result = editingUsername
        ? await updateUser(editingUsername, payload)
        : await createUser(payload);
      notice = `${editingUsername ? 'Updated' : 'Created'} user ${payload.username}`;
      if (result.generatedPassword) {
        generatedUserPassword = {
          username: result.username,
          password: result.generatedPassword
        };
      }
      resetUserForm();
      [users, groups] = await Promise.all([listUsers(), listGroups()]);
    } catch (err) {
      error = err.message;
    }
  }

  async function resetPassword(user) {
    error = '';
    notice = '';
    generatedUserPassword = null;
    try {
      const material = await resetUserPassword(user.username);
      generatedUserPassword = {
        username: user.username,
        password: material.secret
      };
      notice = `Reset password for ${user.username}`;
    } catch (err) {
      error = err.message;
    }
  }

  async function removeUser(user) {
    if (!window.confirm(`Delete user ${user.username}?`)) {
      return;
    }
    error = '';
    notice = '';
    generatedUserPassword = null;
    try {
      await deleteUser(user.username);
      notice = `Deleted user ${user.username}`;
      if (editingUsername === user.username) {
        resetUserForm();
      }
      users = await listUsers();
    } catch (err) {
      error = err.message;
    }
  }

  function editUser(user) {
    editingUsername = user.username;
    generatedUserPassword = null;
    userForm = {
      username: user.username,
      displayName: user.displayName,
      email: user.email,
      groups: user.groups.join(', '),
      disabled: user.disabled
    };
  }

  function resetUserForm() {
    editingUsername = '';
    userForm = {
      username: '',
      displayName: '',
      email: '',
      groups: '',
      disabled: false
    };
  }

  async function submitClient() {
    error = '';
    notice = '';
    generatedClientSecret = null;
    try {
      const payload = clientPayload();
      const result = editingClientId
        ? await updateClient(editingClientId, payload)
        : await createClient(payload);
      notice = `${editingClientId ? 'Updated' : 'Created'} client ${payload.clientId}`;
      if (result.generatedClientSecret) {
        generatedClientSecret = {
          clientId: result.clientId,
          secret: result.generatedClientSecret
        };
      }
      resetClientForm();
      [clients, groups] = await Promise.all([listClients(), listGroups()]);
      notice += `. ${RESTART_HINT}`;
    } catch (err) {
      error = err.message;
    }
  }

  async function rotateSecret(client) {
    error = '';
    notice = '';
    generatedClientSecret = null;
    try {
      const material = await rotateClientSecret(client.clientId);
      generatedClientSecret = {
        clientId: client.clientId,
        secret: material.secret
      };
      notice = `Rotated client secret for ${client.clientId}`;
    } catch (err) {
      error = err.message;
    }
  }

  async function removeClient(client) {
    if (!window.confirm(`Delete client ${client.clientId}?`)) {
      return;
    }
    error = '';
    notice = '';
    generatedClientSecret = null;
    try {
      await deleteClient(client.clientId);
      notice = `Deleted client ${client.clientId}`;
      if (editingClientId === client.clientId) {
        resetClientForm();
      }
      clients = await listClients();
    } catch (err) {
      error = err.message;
    }
  }

  function editClient(client) {
    editingClientId = client.clientId;
    generatedClientSecret = null;
    clientForm = {
      clientId: client.clientId,
      clientName: client.clientName,
      public: client.public,
      redirectUris: client.redirectUris.join(', '),
      scopes: client.scopes.join(', '),
      grantTypes: client.grantTypes.join(', '),
      responseTypes: client.responseTypes.join(', '),
      authorizationPolicy: client.authorizationPolicy || 'two_factor',
      requirePkce: client.requirePkce,
      tokenEndpointAuthMethod: client.tokenEndpointAuthMethod || '',
      allowedGroups: client.allowedGroups || [],
      extra: client.extra || {}
    };
    selectedTemplateId = '';
    selectedTemplate = null;
  }

  function resetClientForm() {
    editingClientId = '';
    clientForm = {
      clientId: '',
      clientName: '',
      public: false,
      redirectUris: '',
      scopes: 'openid, profile, email, groups',
      grantTypes: 'authorization_code',
      responseTypes: 'code',
      authorizationPolicy: 'two_factor',
      requirePkce: true,
      tokenEndpointAuthMethod: '',
      allowedGroups: [],
      extra: {}
    };
    selectedTemplateId = '';
    selectedTemplate = null;
  }

  function clientPayload() {
    return {
      ...clientForm,
      redirectUris: splitList(clientForm.redirectUris),
      scopes: splitList(clientForm.scopes),
      grantTypes: splitList(clientForm.grantTypes),
      responseTypes: splitList(clientForm.responseTypes),
      extra: clientForm.extra || {}
    };
  }

  function applyClientTemplate() {
    const template = clientTemplates.find((item) => item.id === selectedTemplateId);
    selectedTemplate = template || null;
    if (!template) {
      return;
    }
    const client = template.client;
    generatedClientSecret = null;
    editingClientId = '';
    clientForm = {
      clientId: client.clientId || '',
      clientName: client.clientName || template.title,
      public: Boolean(client.public),
      redirectUris: (client.redirectUris || []).join(', '),
      scopes: (client.scopes || []).join(', '),
      grantTypes: (client.grantTypes || []).join(', '),
      responseTypes: (client.responseTypes || []).join(', '),
      authorizationPolicy: client.authorizationPolicy || 'two_factor',
      requirePkce: Boolean(client.requirePkce),
      tokenEndpointAuthMethod: client.tokenEndpointAuthMethod || '',
      allowedGroups: [],
      extra: client.extra || {}
    };
  }

  function userPayload() {
    return {
      ...userForm,
      groups: splitList(userForm.groups)
    };
  }

  function toggle(list, value) {
    return list.includes(value) ? list.filter((item) => item !== value) : [...list, value];
  }

  function toggleUserGroup(name) {
    userForm.groups = toggle(splitList(userForm.groups), name).join(', ');
  }

  // ---- groups

  function editGroup(group) {
    editingGroup = group.name;
    groupForm = { name: group.name, members: [...group.members] };
  }

  function resetGroupForm() {
    editingGroup = '';
    groupForm = { name: '', members: [] };
  }

  async function submitGroup() {
    error = '';
    notice = '';
    try {
      await saveGroup(groupForm.name.trim(), groupForm.members);
      notice = `Saved group ${groupForm.name.trim()}`;
      resetGroupForm();
      [users, groups] = await Promise.all([listUsers(), listGroups()]);
    } catch (err) {
      error = err.message;
    }
  }

  async function removeGroup(group) {
    if (!window.confirm(`Remove group ${group.name} from all users?`)) {
      return;
    }
    error = '';
    notice = '';
    try {
      await deleteGroup(group.name);
      notice = `Deleted group ${group.name}`;
      if (editingGroup === group.name) {
        resetGroupForm();
      }
      [users, groups] = await Promise.all([listUsers(), listGroups()]);
    } catch (err) {
      error = err.message;
    }
  }

  // ---- access rules (first matching rule wins)

  function toRuleRow(rule) {
    const subjects = rule.subjects || [];
    return {
      domains: (rule.domains || []).join(', '),
      groups: subjects.filter((s) => /^group:[^&]+$/.test(s)).map((s) => s.slice(6)),
      others: subjects.filter((s) => !/^group:[^&]+$/.test(s)).join(', '),
      policy: rule.policy || 'two_factor',
      extra: rule.extra || null
    };
  }

  function fromRuleRow(row) {
    return {
      domains: splitList(row.domains),
      subjects: [...row.groups.map((g) => `group:${g}`), ...splitList(row.others)],
      policy: row.policy,
      extra: row.extra || undefined
    };
  }

  function addRule() {
    ruleRows = [...ruleRows, { domains: '', groups: [], others: '', policy: 'two_factor', extra: null }];
  }

  function moveRule(index, delta) {
    const target = index + delta;
    if (target < 0 || target >= ruleRows.length) {
      return;
    }
    const next = [...ruleRows];
    [next[index], next[target]] = [next[target], next[index]];
    ruleRows = next;
  }

  function removeRule(index) {
    ruleRows = ruleRows.filter((_, i) => i !== index);
  }

  async function submitAccess() {
    error = '';
    notice = '';
    try {
      access = await updateAccess({ defaultPolicy: access.defaultPolicy, rules: ruleRows.map(fromRuleRow) });
      ruleRows = access.rules.map(toRuleRow);
      groups = await listGroups();
      notice = `Saved access rules. ${RESTART_HINT}`;
    } catch (err) {
      error = err.message;
    }
  }

  function describeExtra(extra) {
    return Object.keys(extra || {}).join(', ');
  }

  function splitList(value) {
    return String(value)
      .split(',')
      .map((item) => item.trim())
      .filter(Boolean);
  }
</script>

<main>
  <header class="topbar">
    <div>
      <h1>Authelia WebUI</h1>
      <p>{config.usersFile || '/config/users_database.yml'} · {config.configFile || '/config/configuration.yml'} · {config.autheliaBinary || 'authelia'}</p>
    </div>
    <div class="top-actions">
      <button class="secondary" type="button" on:click={toggleTheme}>{darkMode ? 'Light mode' : 'Dark mode'}</button>
      <button class="secondary" type="button" on:click={loadAll}>Refresh</button>
    </div>
  </header>

  <section class="tabs" aria-label="Sections">
    <button class:active={activeTab === 'users'} type="button" on:click={() => (activeTab = 'users')}>Users</button>
    <button class:active={activeTab === 'groups'} type="button" on:click={() => (activeTab = 'groups')}>Groups</button>
    <button class:active={activeTab === 'access'} type="button" on:click={() => (activeTab = 'access')}>Access rules</button>
    <button class:active={activeTab === 'clients'} type="button" on:click={() => (activeTab = 'clients')}>Clients</button>
  </section>

  {#if error}
    <div class="alert error">{error}</div>
  {/if}
  {#if notice}
    <div class="alert success">{notice}</div>
  {/if}
  {#if restartLost}
    <div class="alert restart">
      <span>Authelia restarted and ended all sessions, including this one.</span>
      <button class="compact" type="button" on:click={() => window.location.reload()}>Log in again</button>
    </div>
  {:else if restartStatus.enabled && (restartStatus.pending || restarting)}
    <div class="alert restart">
      <span>
        {restarting || restartIn === 0 ? 'Restarting Authelia' : `Authelia restarts in ${restartIn}s to apply the changes`}.
        Everyone has to log in again afterwards.
        {#if restartStatus.lastError}<br />Last attempt failed: {restartStatus.lastError}{/if}
      </span>
      <button class="compact" type="button" on:click={triggerRestart} disabled={restarting}>Restart now</button>
    </div>
  {/if}

  {#if loading}
    <div class="empty">Loading</div>
  {:else if activeTab === 'users'}
    <section class="layout">
      <form class="panel" on:submit|preventDefault={submitUser}>
        <div class="panel-title">
          <h2>{editingUsername ? 'Edit User' : 'Create User'}</h2>
          {#if editingUsername}
            <button class="secondary compact" type="button" on:click={resetUserForm}>Cancel</button>
          {/if}
        </div>
        <label>
          Username
          <input bind:value={userForm.username} autocomplete="off" disabled={Boolean(editingUsername)} required />
        </label>
        <label>
          Display name
          <input bind:value={userForm.displayName} autocomplete="name" />
        </label>
        <label>
          Email
          <input bind:value={userForm.email} type="email" autocomplete="email" required />
        </label>
        <label>
          Groups
          <input bind:value={userForm.groups} placeholder="admins, dev" />
        </label>
        {#if knownGroups.length}
          <div class="chips">
            {#each knownGroups as name}
              <button type="button" class="chip" class:on={splitList(userForm.groups).includes(name)} on:click={() => toggleUserGroup(name)}>{name}</button>
            {/each}
          </div>
        {/if}
        <label class="check">
          <input bind:checked={userForm.disabled} type="checkbox" />
          Disabled
        </label>
        {#if generatedUserPassword}
          <div class="secret-box">
            <span>Password for {generatedUserPassword.username}</span>
            <code>{generatedUserPassword.password}</code>
          </div>
        {/if}
        <button type="submit">{editingUsername ? 'Save user' : 'Create user'}</button>
      </form>

      <section class="panel list">
        <h2>Users</h2>
        {#if users.length === 0}
          <div class="empty">No users found</div>
        {:else}
          {#each users as user}
            <article class="row">
              <div>
                <strong>{user.username}</strong>
                <span>{user.displayName || user.email}</span>
              </div>
              <div class="meta">
                <span>{user.email}</span>
                <span>{user.groups.length ? user.groups.join(', ') : 'no groups'}</span>
                {#if user.disabled}<span class="badge">disabled</span>{/if}
              </div>
              <div class="actions">
                <button class="secondary compact" type="button" on:click={() => editUser(user)}>Edit</button>
                <button class="secondary compact" type="button" on:click={() => resetPassword(user)}>Reset password</button>
                <button class="danger compact" type="button" on:click={() => removeUser(user)}>Delete</button>
              </div>
            </article>
          {/each}
        {/if}
      </section>
    </section>
  {:else if activeTab === 'groups'}
    <section class="layout">
      <form class="panel" on:submit|preventDefault={submitGroup}>
        <div class="panel-title">
          <h2>{editingGroup ? 'Edit Group' : 'Create Group'}</h2>
          {#if editingGroup}
            <button class="secondary compact" type="button" on:click={resetGroupForm}>Cancel</button>
          {/if}
        </div>
        <label>
          Name
          <input bind:value={groupForm.name} autocomplete="off" disabled={Boolean(editingGroup)} required pattern="[A-Za-z0-9_.\-]+" />
        </label>
        <span class="hint">Members</span>
        <div class="chips">
          {#each users as user}
            <button type="button" class="chip" class:on={groupForm.members.includes(user.username)} on:click={() => (groupForm.members = toggle(groupForm.members, user.username))}>{user.username}</button>
          {/each}
        </div>
        <p class="hint">Groups live in the users file. What a group may open is set under Access rules and on each client.</p>
        <button type="submit">Save group</button>
      </form>

      <section class="panel list">
        <h2>Groups</h2>
        {#if groups.length === 0}
          <div class="empty">No groups yet</div>
        {:else}
          {#each groups as group}
            <article class="row">
              <div>
                <strong>{group.name}</strong>
                <span>{group.members.length ? group.members.join(', ') : 'no members'}</span>
              </div>
              <div class="meta">
                <span>Sites: {group.domains.length ? group.domains.join(', ') : 'none by rule'}</span>
                <span>OIDC clients: {group.clients.length ? group.clients.join(', ') : 'none restricted to it'}</span>
              </div>
              <div class="actions">
                <button class="secondary compact" type="button" on:click={() => editGroup(group)}>Edit</button>
                <button class="danger compact" type="button" on:click={() => removeGroup(group)}>Delete</button>
              </div>
            </article>
          {/each}
        {/if}
      </section>
    </section>
  {:else if activeTab === 'access'}
    <form class="panel access" on:submit|preventDefault={submitAccess}>
      <div class="panel-title">
        <h2>Access rules</h2>
        <button type="submit">Save rules</button>
      </div>
      <p class="hint">Applies to sites behind Authelia's forward auth. Rules are checked top to bottom; the first rule that
        matches the domain and the user wins. Users matching no rule get the default policy.</p>
      <label class="inline">
        Default policy
        <select bind:value={access.defaultPolicy}>
          {#each POLICIES as policy}<option value={policy}>{policy}</option>{/each}
        </select>
      </label>
      {#each ruleRows as row, index}
        <div class="rule">
          <div class="rule-head">
            <strong>Rule {index + 1}</strong>
            <div class="actions">
              <button class="secondary compact" type="button" on:click={() => moveRule(index, -1)} disabled={index === 0}>Up</button>
              <button class="secondary compact" type="button" on:click={() => moveRule(index, 1)} disabled={index === ruleRows.length - 1}>Down</button>
              <button class="danger compact" type="button" on:click={() => removeRule(index)}>Remove</button>
            </div>
          </div>
          <div class="rule-grid">
            <label>
              Domains
              <input bind:value={row.domains} placeholder="app.example.com, *.example.com" />
            </label>
            <label>
              Policy
              <select bind:value={row.policy}>
                {#each POLICIES as policy}<option value={policy}>{policy}</option>{/each}
              </select>
            </label>
          </div>
          <span class="hint">Groups (none selected = everyone)</span>
          <div class="chips">
            {#each groups as group}
              <button type="button" class="chip" class:on={row.groups.includes(group.name)} on:click={() => (row.groups = toggle(row.groups, group.name))}>{group.name}</button>
            {/each}
          </div>
          <label>
            Other subjects
            <input bind:value={row.others} placeholder="user:alice, group:a & user:bob" />
          </label>
          {#if row.extra}
            <p class="hint">Also kept from the file: {describeExtra(row.extra)}</p>
          {/if}
        </div>
      {/each}
      <button class="secondary" type="button" on:click={addRule}>Add rule</button>
    </form>
  {:else}
    <section class="layout client-layout">
      <form class="panel" on:submit|preventDefault={submitClient}>
        <div class="panel-title">
          <h2>{editingClientId ? 'Edit OIDC Client' : 'Create OIDC Client'}</h2>
          {#if editingClientId}
            <button class="secondary compact" type="button" on:click={resetClientForm}>Cancel</button>
          {/if}
        </div>
        {#if !editingClientId && clientTemplates.length > 0}
          <label>
            Template
            <select bind:value={selectedTemplateId} on:change={applyClientTemplate}>
              <option value="">Generic</option>
              {#each clientTemplates as template}
                <option value={template.id}>{template.title}</option>
              {/each}
            </select>
          </label>
        {/if}
        <label>
          Client ID
          <input bind:value={clientForm.clientId} autocomplete="off" disabled={Boolean(editingClientId)} required />
        </label>
        <label>
          Client name
          <input bind:value={clientForm.clientName} required />
        </label>
        <label>
          Redirect URIs
          <textarea bind:value={clientForm.redirectUris} placeholder="https://app.example.com/oauth2/callback" required></textarea>
        </label>
        <label class="check">
          <input bind:checked={clientForm.public} type="checkbox" />
          Public client
        </label>
        {#if generatedClientSecret}
          <div class="secret-box">
            <span>Client secret for {generatedClientSecret.clientId}</span>
            <code>{generatedClientSecret.secret}</code>
          </div>
        {/if}
        <label>
          Scopes
          <input bind:value={clientForm.scopes} />
        </label>
        <label>
          Grant types
          <input bind:value={clientForm.grantTypes} />
        </label>
        <label>
          Response types
          <input bind:value={clientForm.responseTypes} />
        </label>
        <label>
          Authorization policy
          <select bind:value={clientForm.authorizationPolicy}>
            <option value="two_factor">two_factor</option>
            <option value="one_factor">one_factor</option>
            <option value="deny">deny</option>
            {#if !['two_factor', 'one_factor', 'deny'].includes(clientForm.authorizationPolicy)}
              <option value={clientForm.authorizationPolicy}>{clientForm.authorizationPolicy} (custom policy)</option>
            {/if}
          </select>
        </label>
        <span class="hint">Allowed groups (none selected = every user)</span>
        <div class="chips">
          {#each groups as group}
            <button type="button" class="chip" class:on={clientForm.allowedGroups.includes(group.name)} on:click={() => (clientForm.allowedGroups = toggle(clientForm.allowedGroups, group.name))}>{group.name}</button>
          {/each}
        </div>
        <label class="check">
          <input bind:checked={clientForm.requirePkce} type="checkbox" />
          Require PKCE
        </label>
        {#if selectedTemplate?.applicationMarkdown}
          <section class="instructions">
            <h3>Application Setup</h3>
            <div class="markdown-body">
              {@html renderMarkdown(selectedTemplate.applicationMarkdown)}
            </div>
          </section>
        {/if}
        <button type="submit">{editingClientId ? 'Save client' : 'Create client'}</button>
      </form>

      <section class="panel list">
        <h2>Clients</h2>
        {#if clients.length === 0}
          <div class="empty">No clients found</div>
        {:else}
          {#each clients as client}
            <article class="row">
              <div>
                <strong>{client.clientId}</strong>
                <span>{client.clientName}</span>
              </div>
              <div class="meta">
                <span>{client.redirectUris.join(', ')}</span>
                <span>{client.scopes.join(', ')}</span>
                <span>{client.allowedGroups?.length ? `Groups: ${client.allowedGroups.join(', ')}` : 'Every user'} · {client.authorizationPolicy}</span>
                <span class="badge">{client.public ? 'public' : 'confidential'}</span>
              </div>
              <div class="actions">
                <button class="secondary compact" type="button" on:click={() => editClient(client)}>Edit</button>
                {#if !client.public}
                  <button class="secondary compact" type="button" on:click={() => rotateSecret(client)}>Rotate secret</button>
                {/if}
                <button class="danger compact" type="button" on:click={() => removeClient(client)}>Delete</button>
              </div>
            </article>
          {/each}
        {/if}
      </section>
    </section>
  {/if}
</main>
