use std::sync::mpsc::{self, RecvTimeoutError, TryRecvError};
use std::thread;
use std::time::Duration;

fn main() {
    let (tx, rx) = mpsc::channel();
    let producer = thread::spawn(move || {
        for i in 0..5 {
            tx.send(i * 10).unwrap();
        }
    });
    producer.join().unwrap();
    let got: Vec<i32> = rx.iter().collect();
    println!("{:?}", got);

    let (tx, rx) = mpsc::channel::<u32>();
    let mut hs = Vec::new();
    for id in 0..4 {
        let tx = tx.clone();
        hs.push(thread::spawn(move || {
            for j in 0..3 {
                tx.send(id * 100 + j).unwrap();
            }
        }));
    }
    drop(tx);
    let mut all: Vec<u32> = Vec::new();
    for v in rx {
        all.push(v);
    }
    all.sort();
    println!("{:?}", all);
    for h in hs {
        h.join().unwrap();
    }

    let (tx, rx) = mpsc::channel::<i32>();
    println!("{:?}", rx.try_recv());
    tx.send(1).unwrap();
    println!("{:?}", rx.try_recv());
    println!("{:?}", rx.try_recv() == Err(TryRecvError::Empty));
    drop(tx);
    println!("{:?}", rx.try_recv());
    println!("{:?}", rx.recv());

    let (tx, rx) = mpsc::channel::<i32>();
    drop(rx);
    let e = tx.send(5);
    println!("{:?}", e);
    if let Err(err) = e {
        println!("{} / {}", err, err.0);
    }

    let (tx, rx) = mpsc::channel::<i32>();
    println!("{:?}", rx.recv_timeout(Duration::from_millis(10)));
    let h = thread::spawn(move || {
        thread::sleep(Duration::from_millis(20));
        tx.send(99).unwrap();
    });
    println!("{:?}", rx.recv_timeout(Duration::from_secs(5)));
    h.join().unwrap();
    println!("{:?}", rx.recv_timeout(Duration::from_millis(10)) == Err(RecvTimeoutError::Disconnected));

    let (tx, rx) = mpsc::sync_channel::<i32>(2);
    let h = thread::spawn(move || {
        for i in 0..6 {
            tx.send(i).unwrap();
        }
        println!("producer done");
    });
    thread::sleep(Duration::from_millis(30));
    let v: Vec<i32> = rx.iter().collect();
    println!("{:?}", v);
    h.join().unwrap();

    let (tx, rx) = mpsc::sync_channel::<i32>(1);
    println!("{:?}", tx.try_send(1));
    println!("{:?}", tx.try_send(2));
    println!("{:?}", rx.recv());
    drop(rx);
    println!("{:?}", tx.try_send(3));

    // request/response over two channels
    let (req_tx, req_rx) = mpsc::channel::<(i32, mpsc::Sender<i32>)>();
    let server = thread::spawn(move || {
        for (n, reply) in req_rx {
            reply.send(n * n).unwrap();
        }
    });
    for n in 1..=3 {
        let (rtx, rrx) = mpsc::channel();
        req_tx.send((n, rtx)).unwrap();
        println!("{}^2 = {}", n, rrx.recv().unwrap());
    }
    drop(req_tx);
    server.join().unwrap();

    let (tx, rx) = mpsc::channel();
    tx.send("a").unwrap();
    tx.send("b").unwrap();
    println!("{:?}", rx.try_iter().collect::<Vec<_>>());
}
