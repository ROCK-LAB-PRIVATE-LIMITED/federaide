// Both frames stay in place. Only the first participates in homepage layout.
function initReplay(screen, source, fullPage = false) {
    const buffer = screen.cloneNode(false);
    buffer.removeAttribute('name');
    buffer.removeAttribute('data-src');
    Object.assign(buffer.style, { position: 'absolute', inset: '0', visibility: 'hidden' });
    screen.after(buffer);

    let current = null;
    let incoming = screen;
    let visible = fullPage;
    let ready = false;
    let finished = true;
    let path = new URL(source, document.baseURI);
    let loading = false;

    function update() {
        const active = visible && !document.hidden;
        if (current) current.contentDocument.documentElement.classList.toggle('playing', active);
        if (!active) return;

        if (finished && ready) {
            if (current) current.style.visibility = 'hidden';
            current = incoming;
            current.style.visibility = 'visible';
            current.contentDocument.documentElement.classList.add('playing');
            current.contentDocument.querySelector('.strip').addEventListener('animationend', () => {
                finished = true;
                update();
            }, { once: true });
            incoming = current === screen ? buffer : screen;
            ready = finished = false;
        }
        if (!ready && !loading) {
            loading = true;
            incoming.contentWindow.location.replace(path.href);
        }
    }

    async function prepare(event) {
        const frame = event.target;
        const doc = frame.contentDocument;
        const next = doc?.querySelector('meta[name="next-chunk"]');
        if (frame !== incoming || !next) return;
        const grid = doc.querySelector('section');
        if (fullPage) {
            const style = doc.createElement('style');
            style.textContent = `
                body { display: grid; place-items: center; height: 100vh; }
                main { padding: 0; border-radius: 0; }
                section { font-size: 100px; }
            `;
            doc.head.append(style);
        }
        await doc.fonts.ready;
        if (fullPage) {
            const { width, height } = grid.getBoundingClientRect();
            grid.style.fontSize = `min(${10000 / width}vw, ${10000 / height}vh)`;
        }
        // Each strip can travel hundreds of rows. Fractional line boxes accumulate
        // rounding error relative to translateY, making stationary text wobble.
        const rows = grid.querySelectorAll('.slot').length;
        const fitRows = () => {
            const padding = parseFloat(doc.defaultView.getComputedStyle(grid.parentElement).paddingTop);
            const available = (frame.clientHeight - 2 * padding) / rows;
            const pitch = parseFloat(doc.defaultView.getComputedStyle(grid).fontSize) * 1.3;
            grid.style.setProperty('--pitch', Math.max(1, Math.min(Math.round(pitch), Math.floor(available))) + 'px');
        };
        fitRows();
        doc.defaultView.addEventListener('resize', fitRows);
        // The last segment points to 000.html. Buffer it just like any other segment.
        path = new URL(next.content, doc.baseURI);
        loading = false;
        ready = true;
        update();
    }

    screen.style.visibility = 'hidden';
    screen.addEventListener('load', prepare);
    buffer.addEventListener('load', prepare);
    document.addEventListener('visibilitychange', update);
    if (fullPage) {
        update();
    } else if ('IntersectionObserver' in window) {
        new IntersectionObserver(entries => {
            visible = entries[entries.length - 1].isIntersecting;
            update();
        }).observe(screen.parentElement);
    } else {
        const check = () => {
            const rect = screen.getBoundingClientRect();
            visible = rect.top < innerHeight && rect.bottom > 0;
            update();
        };
        addEventListener('scroll', check, { passive: true });
        addEventListener('resize', check);
        check();
    }
}
