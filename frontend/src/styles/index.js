// Bundle all palettes eagerly so switching themes never waits for a stylesheet.
import.meta.glob('./themes/*.css', { eager: true });
import './index.css';
