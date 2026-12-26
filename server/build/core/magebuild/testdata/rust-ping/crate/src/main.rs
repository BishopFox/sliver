use std::{env, process};

fn main() {
    if env::args_os().skip(1).eq(["ping"]) {
        println!("pong");
    } else {
        eprintln!("usage: rust-ping ping");
        process::exit(2);
    }
}
