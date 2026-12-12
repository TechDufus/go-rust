// std::process: output() capture and exit status, piped stdin/stdout through
// spawn, BufReader over a child stdout, env / env_clear / current_dir,
// a missing program (NotFound), try_wait, kill and a signal status, and
// Debug / Display of Command, Output and ExitStatus.
use std::io::{BufRead, BufReader, Read, Write};
use std::process::{Command, Stdio};

fn main() {
    let out = Command::new("sh").arg("-c").arg("echo out; echo err >&2; exit 3").output().unwrap();
    println!("{:?}", out);
    println!("{} {:?} {}", out.status.success(), out.status.code(), out.status);
    println!("{:?}", String::from_utf8_lossy(&out.stdout));

    let mut cmd = Command::new("tr");
    cmd.args(["a-z", "A-Z"]).stdin(Stdio::piped()).stdout(Stdio::piped());
    println!("{:?}", cmd);
    let mut child = cmd.spawn().unwrap();
    {
        let mut stdin = child.stdin.take().unwrap();
        stdin.write_all(b"hello\nworld\n").unwrap();
        write!(stdin, "n={}\n", 42).unwrap();
    }
    let mut s = String::new();
    child.stdout.take().unwrap().read_to_string(&mut s).unwrap();
    let st = child.wait().unwrap();
    println!("{:?} {}", s, st.success());

    let mut c2 = Command::new("printf").arg("a\\nb\\nc\\n").stdout(Stdio::piped()).spawn().unwrap();
    let lines: Vec<String> = BufReader::new(c2.stdout.take().unwrap()).lines().map(|l| l.unwrap()).collect();
    println!("{:?} {:?}", lines, c2.wait().unwrap().code());

    let st = Command::new("sh").arg("-c").arg("exit 7").env("FOO", "bar").current_dir("/tmp").status().unwrap();
    println!("{} {:?}", st, st.code());
    let o = Command::new("sh").arg("-c").arg("echo $FOO; pwd").env("FOO", "bar").current_dir("/").output().unwrap();
    println!("{:?}", String::from_utf8(o.stdout).unwrap());
    let o = Command::new("env").env_clear().env("A", "1").output().unwrap();
    println!("{:?}", String::from_utf8(o.stdout).unwrap());
    let e = Command::new("definitely-not-a-program-xyz").output().unwrap_err();
    println!("{:?}", e.kind());
    let mut k = Command::new("sleep").arg("5").spawn().unwrap();
    println!("{:?}", k.try_wait().unwrap());
    k.kill().unwrap();
    let ks = k.wait().unwrap();
    println!("{} {:?} {:?}", ks, ks.code(), ks);
}
