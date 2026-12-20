// Presentation only. Credentials never go into localStorage, route badges or node listings.
const frp = (() => {
  const get = (id) => document.getElementById(id);
  const session = get("connectionDialog"),
    dialog = get("nodeDialog");
  const modes = [...get("frpModes").children];
  const endpoint = "/api/v1/frp/nodes";
  const hints = {
    direct: "使用目标主机的地址和端口，也可填写已有的 TCP 映射地址。",
    auto: "优先尝试 XTCP 直连，超时后改用 STCP 中转。两个代理需指向同一 SSH 服务。",
    xtcp: "仅尝试 P2P 直连。若网络不支持打洞，连接将失败。",
    stcp: "通过 FRP 节点中转数据，无需在公网开放 SSH 端口。",
  };
  let mode = "direct",
    nodes = [],
    editing,
    pending = false;
  function result(id, text, error = false) {
    const box = get(id);
    box.textContent = text;
    box.hidden = !text;
    box.classList.toggle("error", error);
    if (text) box.scrollIntoView({ block: "nearest" });
  }
  const message = (text, error) => result("sessionResult", text, error);
  function layout(selected) {
    const ftp = get("connectionProtocol").value === "ftp";
    mode = ftp ? "direct" : selected;
    for (const b of modes) {
      b.disabled = ftp && b.dataset.mode !== "direct";
      b.setAttribute("aria-pressed", mode === b.dataset.mode);
    }
    get("frpHint").textContent = ftp ? "FTP 仅支持直接连接。如需使用 FRP，请选择 SFTP。" : hints[mode];
    get("loginHeading").textContent = ftp ? "FTP 登录" : "SSH 登录";
    get("directEndpoint").hidden = mode !== "direct";
    get("frpFields").hidden = mode === "direct";
    for (const id of ["xNameField", "xKeyField", "p2pField", "keepField"]) get(id).hidden = mode === "stcp";
    get("sNameField").hidden = mode === "xtcp";
    get("sNameLabel").textContent = mode === "auto" ? "STCP 备用代理名称" : "STCP 代理名称";
    get("sharedField").hidden = get("waitField").hidden = mode !== "auto";
    get("sKeyField").hidden = mode === "xtcp" || (mode === "auto" && get("sharedKey").checked);
    message("");
  }
  function config() {
    if (mode === "direct") return null;
    return {
      mode,
      node_id: get("frpNode").value,
      xtcp_name: get("xName").value,
      stcp_name: get("sName").value,
      xtcp_key: mode === "stcp" ? "" : get("xKey").value,
      stcp_key: get("sKeyField").hidden ? "" : get("sKey").value,
      shared: mode === "auto" && get("sharedKey").checked,
      server_user: get("serverUser").value,
      protocol: get("p2pProtocol").value,
      timeout_ms: Number(get("frpWait").value || 3000),
      bind_port: Number(get("bindPort").value),
      keep_open: get("keepTunnel").checked,
      compression: get("compressTunnel").checked,
    };
  }
  function fillNodes(id) {
    const select = get("frpNode");
    select.replaceChildren(...nodes.map((n) => new Option(`${n.name}　·　${n.host}:${n.port}`, n.id)));
    if (!nodes.length) select.add(new Option("请先添加 FRP 节点", ""));
    if (id) select.value = id;
  }
  async function reset(c = {}) {
    get("frpNode").replaceChildren();
    mode = c.mode || "direct";
    get("xName").value = c.xtcp_name || "";
    get("sName").value = c.stcp_name || "";
    get("sharedKey").checked = c.mode === "auto" ? c.shared : true;
    get("xKey").placeholder = c.xtcp_name ? "已保存，留空不修改" : "输入访问密钥";
    get("sKey").placeholder = c.stcp_name ? "已保存，留空不修改" : "输入访问密钥";
    get("serverUser").value = c.server_user || "";
    get("p2pProtocol").value = c.protocol || "quic";
    get("bindPort").value = c.bind_port || "";
    get("frpWait").value = c.timeout_ms || 3000;
    get("keepTunnel").checked = !!c.keep_open;
    get("compressTunnel").checked = !!c.compression;
    get("frpFields").querySelector("details").open = false;
    layout(mode);
    if (c.node_id) {
      nodes = await api(endpoint);
      fillNodes(c.node_id);
    }
    get("connectionForm").querySelector(".form-grid").scrollTop = 0;
  }
  function selectNode(n = {}) {
    editing = n;
    get("nodeName").value = n.name || "";
    get("nodeHost").value = n.host || "";
    get("nodePort").value = n.port || 7000;
    get("nodeTLS").checked = n.tls !== false;
    get("verifyTLS").checked = !!n.verify_tls;
    get("verifyTLS").disabled = !get("nodeTLS").checked;
    get("nodeUser").value = n.user || "";
    get("nodeSTUN").value = n.stun || "";
    get("nodeToken").value = "";
    get("nodeToken").placeholder = n.has_token ? "已保存，留空不修改" : "输入节点认证令牌";
    get("removeNode").hidden = !n.id;
    get("removeNode").disabled = !!n.references;
    get("nodeRefs").textContent = n.references
      ? `此节点已关联 ${n.references} 个会话。修改将在这些会话下次连接时生效。`
      : "节点可供多个会话共用。在会话中填写设备的代理名称和访问密钥。";
    get("nodeList").replaceChildren(
      ...nodes.map((node) => {
        const button = document.createElement("button");
        button.type = "button";
        button.textContent = node.name;
        button.classList.toggle("selected", node.id === n.id);
        const address = document.createElement("small");
        address.textContent = `${node.host}:${node.port}`;
        button.append(address);
        button.onclick = () => selectNode(node);
        return button;
      }),
    );
    result("nodeResult", "");
  }
  async function openNodes() {
    try {
      nodes = await api(endpoint);
      selectNode(nodes.find((n) => n.id === get("frpNode").value) || nodes[0]);
      get("saveNode").textContent = session.open ? "保存并使用" : "保存";
      dialog.showModal();
    } catch (e) {
      if (session.open) message(e.message, true);
      else toast(e.message, "error");
    }
  }
  async function updateNode(action) {
    if (action === "delete" && !confirm(`删除节点“${editing.name}”？`)) return;
    if (action !== "delete" && !get("nodeForm").reportValidity()) return;
    const data = {
      id: editing.id,
      name: get("nodeName").value,
      host: get("nodeHost").value,
      port: Number(get("nodePort").value),
      user: get("nodeUser").value,
      token: get("nodeToken").value,
      tls: get("nodeTLS").checked,
      verify_tls: get("nodeTLS").checked && get("verifyTLS").checked,
      stun: get("nodeSTUN").value,
    };
    const test = action === "test";
    busy(true);
    try {
      if (test) result("nodeResult", "正在连接 FRP 节点…");
      if (action === "delete") await api(`${endpoint}/${encodeURIComponent(editing.id)}`, { method: "DELETE" });
      else {
        const saved = await api(endpoint + (test ? "/test" : ""), { method: "POST", body: JSON.stringify(data) });
        if (test) return result("nodeResult", "节点可用，认证成功。");
        editing = saved;
      }
      nodes = await api(endpoint);
      if (action === "delete") {
        fillNodes(get("frpNode").value);
        selectNode(nodes[0]);
      } else {
        fillNodes(editing.id);
        dialog.close();
      }
    } catch (e) {
      result("nodeResult", e.payload?.detail || e.message, true);
    } finally {
      busy(false);
    }
  }
  function busy(on) {
    pending = on;
    for (const modal of [session, dialog]) modal.querySelector("form").inert = on;
  }
  function label(route) {
    return route.path === "stcp" ? "STCP 中转" : "XTCP 直连";
  }
  async function test(data) {
    data.fingerprint = "";
    message("正在测试连接…");
    const probe = () => api("/api/v1/sessions/test", { method: "POST", body: JSON.stringify(data) });
    let info;
    try {
      info = await probe();
    } catch (e) {
      if (e.payload?.code !== "HOST_KEY_UNKNOWN") throw e;
      if (!confirm(`请核对 SSH 主机指纹：\n${e.payload.fingerprint}\n\n仅本次测试信任此指纹？`))
        return message("已取消测试");
      data.fingerprint = e.payload.fingerprint;
      info = await probe();
    }
    message(`${info.route ? label(info.route) : "直接连接"}成功，${info.kind.toUpperCase()} 登录正常。`);
  }
  function badge(item, route) {
    if (!route) return;
    const tag = document.createElement("span");
    tag.className = `frp-tag ${route.path}`;
    tag.textContent = route.path === "stcp" ? "中转" : "P2P";
    item.append(tag);
  }
  function renderRoute(side) {
    const bar = document.querySelector(`#${side}Pane .pane-status`);
    bar.querySelectorAll(".frp-route,.frp-detail").forEach((node) => node.remove());
    const provider = providerByID(currentProvider(side)),
      r = provider?.route;
    if (!r) return;
    const relay = r.path === "stcp";
    const button = document.createElement("button");
    button.className = `frp-route ${r.path}`;
    button.textContent = `SFTP　·　FRP ${relay ? "中转" : "P2P 直连"} ﹀`;
    const panel = document.createElement("div");
    panel.className = "frp-detail";
    panel.popover = "auto";
    panel.innerHTML = `<header>连接详情<button aria-label="关闭">×</button></header><div class="frp-diagram"></div><dl></dl><footer></footer>`;
    panel.querySelector("button").onclick = () => panel.hidePopover();
    const path = ["本机", ...(relay ? [r.node] : []), provider.name];
    for (const part of path) {
      const stop = document.createElement("span");
      stop.textContent = part;
      panel.querySelector(".frp-diagram").append(stop);
    }
    for (const [key, value] of [
      ["连接方式", (r.mode === "auto" ? "FRP 自动 · " : "") + label(r)],
      ["FRP 节点", r.address],
      ["当前代理", r.proxy],
    ]) {
      const dt = document.createElement("dt"),
        dd = document.createElement("dd");
      dt.textContent = key;
      dd.textContent = value;
      panel.querySelector("dl").append(dt, dd);
    }
    const note = panel.querySelector("footer");
    note.className = r.path;
    note.textContent = !relay
      ? "文件数据在本机与设备之间直接传输。"
      : r.mode === "auto"
        ? "P2P 未建立，已自动切换至 STCP 中转。"
        : "文件数据通过 FRP 节点中转。";
    button.onclick = () => {
      const rect = button.getBoundingClientRect();
      panel.style.left = `${Math.max(5, rect.right - 380)}px`;
      panel.style.bottom = `${innerHeight - rect.top + 6}px`;
      panel.togglePopover();
    };
    bar.append(button, panel);
  }
  modes.forEach(
    (b) =>
      (b.onclick = async () => {
        layout(b.dataset.mode);
        if (mode !== "direct" && !get("frpNode").options.length) {
          try {
            nodes = await api(endpoint);
            fillNodes();
          } catch (e) {
            message(e.message, true);
          }
        }
      }),
  );
  get("nodeTLS").onchange = () => {
    get("verifyTLS").disabled = !get("nodeTLS").checked;
  };
  get("sharedKey").onchange = () => layout(mode);
  get("manageNodes").onclick = get("sidebarFRP").onclick = openNodes;
  get("addNode").onclick = () => {
    selectNode();
    get("nodeName").focus();
  };
  dialog.querySelectorAll("[data-dismiss]").forEach((b) => (b.onclick = () => dialog.close()));
  get("nodeForm").onsubmit = (e) => {
    e.preventDefault();
    updateNode("save");
  };
  get("testNode").onclick = () => updateNode("test");
  get("removeNode").onclick = () => updateNode("delete");
  get("testSession").onclick = () => saveConnection(get("connectionForm"), false, true);
  for (const modal of [session, dialog]) {
    modal.addEventListener("cancel", (e) => {
      if (pending) e.preventDefault();
    });
    modal.addEventListener("close", () =>
      modal.querySelectorAll("input[type=password]").forEach((input) => (input.value = "")),
    );
    modal.addEventListener("input", () => result(modal === session ? "sessionResult" : "nodeResult", ""));
  }
  setInterval(() => {
    const ids = new Set(
      [...state.panels.left.tabs, ...state.panels.right.tabs, ...state.preview.items].map((t) => t.provider),
    );
    const open = [...ids].filter((id) => providerByID(id)?.route);
    if (open.length) api("/api/v1/frp/active", { method: "POST", body: JSON.stringify(open) }).catch(() => {});
  }, 30000);
  return { config, reset, protocol: () => layout(mode), message, busy, test, badge, renderRoute };
})();
