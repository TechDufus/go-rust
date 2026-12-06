// A label cannot be a keyword (`'break`, `'static`, `'_`), at its
// definition and at each `break`/`continue` naming it; raw labels can.
fn main() {
    'break: loop {}
    'static: loop {
        break 'static;
    }
    '_: loop {
        continue '_;
    }
    'r#loop: loop {
        break 'r#loop;
    }
    'a: loop {
        break 'a;
    }
}
