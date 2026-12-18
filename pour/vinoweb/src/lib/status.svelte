<script lang="ts">
  import { Tag, InlineLoading } from "carbon-components-svelte";

  let {
    message = "SENSING...",
    status = "standby",
    onAdmin,
  }: {
    message?: string;
    status?: string;
    // Shows the Admin button (fridge admin tray) when set.
    onAdmin?: () => void;
  } = $props();

  const statusTypes: Record<
    string,
    {
      type:
        | "red"
        | "magenta"
        | "purple"
        | "blue"
        | "cyan"
        | "teal"
        | "green"
        | "gray"
        | "cool-gray"
        | "warm-gray"
        | "high-contrast"
        | "outline";
      icon?: string;
      loading?: boolean;
    }
  > = {
    standby: { type: "green", icon: "checkmark--filled" },
    looking: { type: "purple", icon: "search" },
    picking: { type: "blue", loading: true },
    prepping: { type: "blue", loading: true },
    pouring: { type: "teal", loading: true },
    placing: { type: "teal", loading: true },
    waiting: { type: "green", icon: "checkmark--filled" },
    "manual mode": { type: "magenta", icon: "settings" },
    swapping: { type: "cyan", loading: true },
    returning: { type: "cyan", loading: true },
    recovering: { type: "red", loading: true },
  };

  $effect(() => {
    console.log(`Status changed to: ${status}`);
  });

  const currentStatusType = () => {
    return statusTypes[status] || { type: "cool-gray", icon: "undefined" };
  };
</script>

<div class="status-container">
  <div class="status-terminal">
    <div class="terminal-body">
      <div class="status-display">
        <div class="left-content">
          <div class="tag-wrapper">
            <Tag type={currentStatusType().type}>{status.toUpperCase()}</Tag>
          </div>

          <span class="status-message">{message}</span>
        </div>

        <div class="right-content">
          {#if onAdmin}
            <button class="admin-button" onclick={onAdmin}>Admin</button>
          {/if}

          {#if currentStatusType().loading}
            <div class="loading-wrapper">
              <InlineLoading status="active" description="" />
            </div>
          {/if}
        </div>
      </div>
    </div>
  </div>
</div>

<style>
  .status-container {
    width: 100%;
    display: flex;
    justify-content: center;
    align-items: center;
    padding: 10px 0;
  }

  .status-terminal {
    width: 100%;
    background-color: #161616;
    border-radius: 8px;
    overflow: hidden;
    box-shadow: 0 2px 6px rgba(0, 0, 0, 0.2);
    border: 1px solid #393939;
  }

  .terminal-body {
    padding: 16px;
    font-family: "IBM Plex Mono", monospace;
  }

  .status-display {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    margin: 0;
    width: 100%;
  }

  .left-content {
    display: flex;
    align-items: center;
    gap: 12px;
  }

  .right-content {
    display: flex;
    align-items: center;
    gap: 16px;
    margin-left: auto;
  }

  .status-message {
    font-size: 1.2rem;
    color: #ffffff;
    letter-spacing: 0.05em;
  }

  .tag-wrapper :global(.bx--tag) {
    padding: 0 12px;
    height: 24px;
    line-height: 24px;
    font-weight: 600;
  }

  .admin-button {
    font-family: "IBM Plex Mono", monospace;
    font-size: 0.8rem;
    font-weight: 600;
    letter-spacing: 0.05em;
    text-transform: uppercase;
    color: #c6c6c6;
    background: #262626;
    border: 1px solid #525252;
    border-radius: 4px;
    padding: 6px 14px;
    cursor: pointer;
  }

  .admin-button:active {
    background: #393939;
  }

  .loading-wrapper :global(.bx--inline-loading) {
    min-height: 24px;
  }
</style>
