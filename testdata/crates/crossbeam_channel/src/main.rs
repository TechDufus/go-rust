use crossbeam_channel::{bounded, select, unbounded, RecvTimeoutError, TryRecvError, TrySendError};
use std::thread;
use std::time::Duration;

fn main() {
    let (tx, rx) = unbounded::<u32>();
    let producers: Vec<_> = (0..4)
        .map(|id| {
            let tx = tx.clone();
            thread::spawn(move || {
                for i in 0..100 {
                    tx.send(id * 1000 + i).unwrap();
                }
            })
        })
        .collect();
    drop(tx);
    for p in producers {
        p.join().unwrap();
    }
    let mut all: Vec<u32> = rx.iter().collect();
    all.sort();
    println!("{} {} {}", all.len(), all[0], all[399]);
    println!("{:?}", rx.try_recv());

    let (tx, rx) = bounded::<&str>(2);
    tx.send("a").unwrap();
    tx.send("b").unwrap();
    println!("{:?} {} {}", tx.try_send("c"), tx.is_full(), tx.len());
    match tx.try_send("c") {
        Err(TrySendError::Full(v)) => println!("full {}", v),
        other => println!("{:?}", other),
    }
    println!("{:?} {:?} {:?}", rx.recv(), rx.recv(), rx.try_recv() == Err(TryRecvError::Empty));
    println!("{:?}", rx.recv_timeout(Duration::from_millis(5)) == Err(RecvTimeoutError::Timeout));
    println!("{:?}", tx.capacity());

    let (s1, r1) = unbounded::<i32>();
    let (s2, r2) = unbounded::<String>();
    s2.send("hello".to_string()).unwrap();
    select! {
        recv(r1) -> m => println!("r1 {:?}", m),
        recv(r2) -> m => println!("r2 {:?}", m),
        default => println!("none"),
    }
    select! {
        recv(r1) -> m => println!("r1 {:?}", m),
        default => println!("default"),
    }
    drop(s1);
    println!("{:?}", r1.recv());

    let (rtx, rrx) = bounded::<u64>(0);
    let h = thread::spawn(move || {
        let mut sum = 0;
        for v in rrx {
            sum += v;
        }
        sum
    });
    for i in 1..=10 {
        rtx.send(i).unwrap();
    }
    drop(rtx);
    println!("rendezvous sum={}", h.join().unwrap());
    let (dtx, drx) = unbounded::<()>();
    drop(drx);
    println!("{}", dtx.send(()).is_err());
}
