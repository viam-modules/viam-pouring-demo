<script lang="ts">
  import wordmark from "../assets/viam.svg?raw";

  // Left column of the kiosk: who we are, what to do. The step the guest is
  // on gets the lime highlighter.
  let { status }: { status: string } = $props();

  const steps = [
    { n: "01", text: "Grab a glass." },
    { n: "02", text: "Place on the white table area." },
    { n: "03", text: "Enjoy!" },
  ];

  const activeStep = $derived(
    status === "looking" || status === "multiple" ? 1 : status === "waiting" ? 2 : -1
  );
</script>

<aside class="brand-panel">
  <header class="cell site-header">
    <span class="wordmark" aria-label="Viam">{@html wordmark}</span>
    <span class="divider" aria-hidden="true"></span>
    <span class="mono product">Wine pouring demo</span>
  </header>

  <!-- Split in halves like the two camera cells, so the lines meet. -->
  <div class="body">
    <section class="cell hero">
      <span class="eyebrow with-square">Physical AI</span>
      <h1 class="highlighter">Picked by you. Poured&nbsp;by&nbsp;AI.</h1>
    </section>

    <div class="lower">
      <ol class="steps">
        {#each steps as step, i}
          <li class="cell step" class:active={i === activeStep}>
            <span class="mono step-n">{step.n}</span>
            <h4>{step.text}</h4>
          </li>
        {/each}
      </ol>

      <footer class="cell footer">
        <span class="tagline">The harness for physical AI.</span>
      </footer>
    </div>
  </div>
</aside>

<style>
  .brand-panel {
    display: grid;
    grid-template-rows: var(--header-h) minmax(0, 1fr);
    min-height: 0;
    border-right: 1px solid var(--grey);
  }

  .body {
    display: grid;
    grid-template-rows: minmax(0, 1fr) minmax(0, 1fr);
    min-height: 0;
  }

  /* Three steps and the footer share the lower half equally. */
  .lower {
    display: grid;
    grid-template-rows: repeat(4, minmax(0, 1fr));
    min-height: 0;
  }

  .steps {
    display: contents;
  }

  .cell {
    padding: var(--cell-pad);
    border-bottom: 1px solid var(--grey);
  }

  .site-header {
    display: flex;
    align-items: center;
    gap: calc(16px * var(--scale));
    padding-top: 0;
    padding-bottom: 0;
  }

  .wordmark {
    display: flex;
  }
  .wordmark :global(svg) {
    height: calc(22px * var(--scale));
    width: auto;
    fill: var(--text);
  }

  .divider {
    width: 1px;
    height: calc(28px * var(--scale));
    background: var(--grey);
  }

  .product {
    font-size: var(--mono-chrome);
    color: var(--text);
  }

  .hero {
    display: flex;
    flex-direction: column;
    justify-content: center;
    gap: calc(24px * var(--scale));
  }

  .hero h1 {
    max-width: 12ch;
  }

  .steps {
    list-style: none;
  }

  .step {
    position: relative;
    display: flex;
    align-items: center;
    padding-top: 0;
    padding-bottom: 0;
    gap: calc(20px * var(--scale));
    color: var(--text-muted);
    transition: color 0.3s;
  }

  /* Highlighter: 1px lime rule beside the current step, inside the cell. */
  .step::before {
    content: "";
    position: absolute;
    left: calc(var(--cell-pad) / 2);
    top: 28%;
    bottom: 28%;
    width: 1px;
    background: var(--brand-1);
    opacity: 0;
    transition: opacity 0.3s;
  }

  .step h4 {
    color: inherit;
  }

  .step-n {
    font-size: var(--caption);
    letter-spacing: 1px;
  }

  .step.active {
    color: var(--text);
  }

  .step.active::before {
    opacity: 1;
  }

  .step.active .step-n {
    color: var(--brand-1);
  }

  .footer {
    display: flex;
    align-items: center;
    padding-top: 0;
    padding-bottom: 0;
    border-bottom: none;
  }

  .tagline {
    font-size: var(--caption);
    color: var(--text-muted);
  }
</style>
