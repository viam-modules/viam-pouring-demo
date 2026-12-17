<script lang="ts">
  import { getCookie, setCookie } from "typescript-cookie";
  import { ViamProvider } from "@viamrobotics/svelte-sdk";

  import logo from "./assets/viam.svg";
  import Main from "./main.svelte";

  let myState = $state({ error: "", machineId: "", host: "", credentials: {} });

  function getHostAndCredentials() {
    const parts = window.location.pathname.split("/");
    if (parts && parts.length >= 3 && parts[1] == "machine") {
      const machineId = parts[2];
      myState.machineId = machineId;
      const cookieValue = getCookie(machineId);
      if (cookieValue) {
        const parsedValue = JSON.parse(cookieValue);
        return [
          parsedValue.hostname,
          {
            type: "api-key",
            payload: parsedValue.key,
            authEntity: parsedValue.id,
          },
        ];
      }
    }

    const defaultCookie = getCookie("default-host");
    if (defaultCookie && defaultCookie != "") {
      const parsedDefault = JSON.parse(defaultCookie);
      return [
        parsedDefault.hostname,
        {
          type: "api-key",
          payload: parsedDefault.key,
          authEntity: parsedDefault.id,
        },
      ];
    }

    const host = getCookie("host");
    const keyId = getCookie("api-key-id");
    const key = getCookie("api-key");

    if (host && host != "") {
      return [host, { type: "api-key", payload: key, authEntity: keyId }];
    }

    return ["", {}];
  }

  function init() {
    const [host, credentials] = getHostAndCredentials();
    if (host != "") {
      myState.host = host;
      myState.credentials = credentials;
    }
  }

  function saveHostInfo() {
    if (!myState.machineId) {
      throw "neeed a machineId";
    }
    const host =
      (document.getElementById("in_host") as HTMLInputElement)?.value || "";
    const id =
      (document.getElementById("in_id") as HTMLInputElement)?.value || "";
    const key =
      (document.getElementById("in_key") as HTMLInputElement)?.value || "";

    if (host == "") {
      myState.error = "need a host";
      return;
    }
    if (id == "") {
      myState.error = "need an id";
      return;
    }
    if (key == "") {
      myState.error = "need a key";
      return;
    }

    setCookie(
      myState.machineId,
      JSON.stringify({ hostname: host, key: key, id: id })
    );
  }

  init();
</script>

<main>
  {#if myState.error}
    <p class="error mono">{myState.error}</p>
  {/if}

  {#if myState.host}
    <Main host={myState.host} credentials={myState.credentials} />
    <!-- <ComponentPreview host={myState.host} credentials={myState.credentials} /> -->
  {:else}
    <div class="credentials-form">
      <span class="eyebrow with-square">Setup</span>
      <h3 class="form-title">Connect the kiosk to a machine.</h3>
      <div class="form-group">
        <label for="in_host">Host</label>
        <input id="in_host" type="text" />
      </div>
      <div class="form-group">
        <label for="in_id">API key ID</label>
        <input id="in_id" type="text" />
      </div>
      <div class="form-group">
        <label for="in_key">API key</label>
        <input id="in_key" type="password" />
      </div>
      <button onclick={saveHostInfo} class="save-button">Save</button>
    </div>
  {/if}
</main>

<style>
  .error {
    position: fixed;
    top: 0;
    left: 0;
    right: 0;
    z-index: 2000;
    padding: 12px var(--gutter);
    font-size: var(--mono-chrome);
    color: var(--status-error);
    background: var(--black-secondary);
    border-bottom: 1px solid var(--status-error);
  }

  .credentials-form {
    max-width: 480px;
    margin: 15vh auto 0;
    padding: 56px 40px;
    background: var(--black-secondary);
    border: 1px solid var(--grey);
    display: flex;
    flex-direction: column;
    gap: 20px;
  }

  .form-title {
    margin-bottom: 8px;
  }

  .form-group {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .form-group label {
    font-family: var(--font-mono);
    font-size: 12px;
    text-transform: uppercase;
    letter-spacing: 1px;
    color: var(--text-muted);
  }

  .form-group input {
    width: 100%;
    padding: 12px 14px;
    border: 1px solid var(--grey);
    border-radius: 0;
    background: var(--black);
    color: var(--text);
    font-family: var(--font-mono);
    font-size: 14px;
  }

  .form-group input:focus {
    outline: none;
    border-color: var(--brand-1);
  }

  /* Button: lime, square, sentence case, black text. One per view. */
  .save-button {
    align-self: flex-start;
    margin-top: 8px;
    background: var(--brand-1);
    color: #000;
    padding: 14px 25.6px;
    border: none;
    border-radius: 0;
    font-family: var(--font-sans);
    font-size: 16px;
    letter-spacing: -0.15px;
    cursor: pointer;
  }

  .save-button:focus-visible {
    outline: 1px solid var(--text);
    outline-offset: 3px;
  }
</style>
