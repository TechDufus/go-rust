//~ E0277
fn boo() {}
async fn fut() {}
async fn f() {
    boo().await;
    let r = &fut();
    r.await;
    (&fut()).await;
    // fine: awaiting futures
    fut().await;
    let g = fut();
    g.await;
}
fn main() {
    for _ in ..10 {}
    for _ in ..=10 {}
    let _ = 1 + ();
    let _ = 1u32 * ();
    // fine
    for _ in 0..10 {}
    let _ = 1 + 2;
}
