use std::time::Duration;
use tokio::sync::mpsc;

#[tokio::main(flavor = "multi_thread", worker_threads = 2)]
async fn compute(n: u64) -> u64 {
    let mut handles = Vec::new();
    for i in 0..n {
        handles.push(tokio::spawn(async move { i * i }));
    }
    let mut total = 0;
    for h in handles {
        total += h.await.unwrap();
    }
    total
}

#[tokio::main(flavor = "current_thread")]
async fn sum_async(xs: Vec<u32>) -> u32 {
    tokio::time::sleep(Duration::from_millis(1)).await;
    xs.iter().sum()
}

async fn fallible(ok: bool) -> Result<u32, String> {
    if ok {
        Ok(5)
    } else {
        Err("failed".to_string())
    }
}

#[tokio::main]
async fn run() -> Result<(), Box<dyn std::error::Error>> {
    let (tx, mut rx) = mpsc::channel(2);
    tokio::spawn(async move {
        for i in 0..4u32 {
            tx.send(i).await.unwrap();
        }
    });
    let mut got = Vec::new();
    while let Some(v) = rx.recv().await {
        got.push(v);
    }
    println!("{:?}", got);
    let (a, b) = tokio::try_join!(fallible(true), fallible(true))?;
    println!("{}", a + b);
    println!("{:?}", tokio::try_join!(fallible(true), fallible(false)));
    tokio::select! {
        v = async { 1 } => println!("select {}", v),
        _ = tokio::time::sleep(Duration::from_secs(60)) => println!("slow"),
    }
    let timed = tokio::time::timeout(Duration::from_millis(5), std::future::pending::<()>()).await;
    println!("{}", timed.is_err());
    Ok(())
}

fn main() {
    println!("{}", compute(10));
    println!("{}", sum_async(vec![1, 2, 3]));
    let t = std::thread::spawn(|| compute(4));
    println!("{}", t.join().unwrap());
    run().unwrap();
    println!("done");
}
