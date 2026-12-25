# Built-in SSH preview review

The preview remains opt-in. Existing profiles, imports, Quick Connect and unsaved Files destinations continue to use system OpenSSH by default.

## Local SFTP measurements

The Linux test used one loopback OpenSSH server with internal SFTP, an encrypted Ed25519 key, and the same KaliumTerm SFTP implementation. Each mode uploaded and downloaded 16 MiB of random bytes five times in rotating order. All downloads matched the input. The table shows medians.

| Mode | Open time | Extra key prompts | Go allocations on open | Upload | Download |
| --- | ---: | ---: | ---: | ---: | ---: |
| System OpenSSH | 351.31 ms | 1 | 103 KiB | 176.81 MiB/s | 184.16 MiB/s |
| Built-in, separate connection | 275.55 ms | 1 | 292 KiB | 213.96 MiB/s | 430.45 MiB/s |
| Built-in, terminal connection | 1.29 ms | 0 | 4 KiB | 205.36 MiB/s | 403.99 MiB/s |

Open time includes key unlock when required and SFTP initialization. The terminal was already authenticated. Allocations cover the Go process during opening and exclude the external SSH process. They do not measure peak resident memory. The embedded server test also checks that sharing Files with a terminal causes only one login.

Both built-in modes exceeded the OpenSSH throughput baseline on this machine. These results cover loopback only. To repeat on Linux with OpenSSH client and server installed, run the following command and check that the fixture ran.

```sh
KALIUMTERM_MEASURE_SFTP=1 go test -v ./native -run '^TestLoginWithOpenSSH$' -count=1
```

## Before changing the default

- Test a public preview on real servers. Record the preview version, server versions and platforms, authentication methods, reconnects, and transfer results.
- Confirm interactive prompts, agent access, session cancellation, and listener scope on each supported platform. Exercise server channel limits and interrupted transfers.
- Review sustained connection cycling for retained goroutines and memory. The automated jump test checks socket closure over ten cycles.
- Recheck CI, trust and credential handling, and any reported regressions before promoting. Update installation instructions and the public site when promotion is approved.
