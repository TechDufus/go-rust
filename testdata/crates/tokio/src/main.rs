use tokio::sync::{mpsc, oneshot, Mutex};
use std::sync::Arc;

async fn double(x: u32) -> u32 {
    tokio::task::yield_now().await;
    x * 2
}

#[tokio::main(flavor = "current_thread")]
async fn main() {
    println!("{}", double(21).await);
    let (tx, mut rx) = mpsc::channel::<u32>(4);
    let p = tokio::spawn(async move {
        for i in 0..3 {
            tx.send(i).await.unwrap();
        }
    });
    let mut got = vec![];
    while let Some(v) = rx.recv().await {
        got.push(v);
    }
    p.await.unwrap();
    println!("{:?}", got);
    let (otx, orx) = oneshot::channel();
    tokio::spawn(async move { otx.send("done").unwrap() });
    println!("{}", orx.await.unwrap());
    let m = Arc::new(Mutex::new(0));
    let mut hs = vec![];
    for _ in 0..5 {
        let m = m.clone();
        hs.push(tokio::spawn(async move { *m.lock().await += 1 }));
    }
    for h in hs {
        h.await.unwrap();
    }
    println!("{}", *m.lock().await);
    let (a, b) = tokio::join!(double(1), double(2));
    println!("{} {}", a, b);
}
