import { api, getToken, setToken, onAuthFailure } from "./base.js";

let readOnly = true;
export function isReadOnly(){ return readOnly; }

function consumeLoginLink(){
  if(!location.hash.startsWith("#login=")) return false;
  const params = new URLSearchParams(location.hash.slice(1));
  const token = params.get("login") || "";
  history.replaceState(null, "", location.pathname + location.search);
  setToken(token);
  return true;
}

export function initAuth(start){
  let checking = false, started = false, invalidated = false;
  const input = document.getElementById("token");
  const button = document.getElementById("tokenbtn");
  const message = document.getElementById("autherror");
  window.addEventListener("hashchange", e => {
    if(!consumeLoginLink()) return;
    e.stopImmediatePropagation();
    invalidated = true;
    location.reload();
  });
  const fail = text => {
    document.getElementById("gate").classList.remove("hidden");
    document.getElementById("app").classList.remove("active");
    if(message) message.textContent = text;
  };
  const refuse = () => {
    if(invalidated) return;
    setToken("");
    if(started){
      invalidated = true;
      location.reload();
    } else {
      fail("Токен недействителен. Введите действующий токен.");
    }
  };
  onAuthFailure(refuse);
  const login = async token => {
    if(checking || started || !token) return;
    if(/[^ -~]/.test(token)) return refuse(); // no request can carry it
    checking = true;
    button.disabled = true;
    setToken(token);
    try {
      const r = await api("/api/auth");
      if(!r.ok){
        if(r.status !== 401) fail("Не удалось войти. Попробуйте ещё раз.");
        return;
      }
      const access = await r.json();
      if(invalidated) return;
      readOnly = !!access.read_only;
      input.value = "";
      if(message) message.textContent = "";
      started = true;
      start(access.user);
    } catch(_){ fail("Не удалось связаться с сервером. Попробуйте ещё раз."); }
    finally { checking = false; button.disabled = false; }
  };
  button.addEventListener("click", () => login(input.value.trim()));
  input.addEventListener("keydown", e => { if(e.key === "Enter") login(input.value.trim()); });
  consumeLoginLink();
  if(getToken()) login(getToken());
}
