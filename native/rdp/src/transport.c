// TLS over memory BIOs. Go owns the socket and verifies the DER chain before
// any CredSSP or Client Info exchange. Each connection has its own SSL_CTX.
#include <openssl/ssl.h>
#include <openssl/err.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef int (*SecurityCheck)(const SSL *, const SSL_CTX *, int, int, int, void *, void *);
typedef struct {
    SSL *ssl;
    SecurityCheck check;
    void *extra;
    char error[256];
} Engine;

static int compatible(const SSL *ssl, const SSL_CTX *ctx, int op, int bits,
                      int nid, void *other, void *extra) {
    Engine *e = extra;
    if (e->check(ssl, ctx, op, bits, nid, other, e->extra))
        return 1;
    if (op == SSL_SECOP_VERSION)
        return nid == TLS1_VERSION || nid == TLS1_1_VERSION;
    // Windows Server 2012 can require RSA-SHA1 even with TLS 1.2.
    // TLS 1.0/1.1 use the implicit MD5+SHA1 signature for RSA.
    if (op == SSL_SECOP_SIGALG_SUPPORTED || op == SSL_SECOP_SIGALG_SHARED ||
        op == SSL_SECOP_SIGALG_CHECK || op == SSL_SECOP_SIGALG_MASK)
        return nid == NID_sha1 || nid == NID_md5_sha1;
    return 0;
}

static Engine *begin(int legacy) {
    if (!OPENSSL_init_ssl(OPENSSL_INIT_NO_LOAD_CONFIG, NULL))
        return NULL;
    SSL_CTX *ctx = SSL_CTX_new(TLS_client_method());
    if (!ctx)
        return NULL;
    Engine *e = calloc(1, sizeof(*e));
    if (!e)
        goto fail;
    SSL_CTX_set_session_cache_mode(ctx, SSL_SESS_CACHE_OFF);
    SSL_CTX_set_options(ctx, SSL_OP_NO_RENEGOTIATION | SSL_OP_NO_COMPRESSION);
    if (!SSL_CTX_set_min_proto_version(ctx, legacy ? TLS1_VERSION : TLS1_2_VERSION))
        goto fail;
    if (legacy) {
        e->check = SSL_CTX_get_security_callback(ctx);
        e->extra = SSL_CTX_get0_security_ex_data(ctx);
        if (!e->check)
            goto fail;
        SSL_CTX_set0_security_ex_data(ctx, e);
        SSL_CTX_set_security_callback(ctx, compatible);
        SSL_CTX_set_options(ctx, SSL_OP_DONT_INSERT_EMPTY_FRAGMENTS);
    }
    if (!SSL_CTX_set_cipher_list(ctx, "ECDHE+AESGCM:ECDHE+CHACHA20:ECDHE+AES:!aNULL:!eNULL"))
        goto fail;
    e->ssl = SSL_new(ctx);
    if (!e->ssl)
        goto fail;
    SSL_set0_rbio(e->ssl, BIO_new(BIO_s_mem()));
    SSL_set0_wbio(e->ssl, BIO_new(BIO_s_mem()));
    if (!SSL_get_rbio(e->ssl) || !SSL_get_wbio(e->ssl))
        goto fail;
    SSL_set_connect_state(e->ssl);
    SSL_CTX_free(ctx);
    return e;
fail:
    if (e)
        SSL_free(e->ssl);
    SSL_CTX_free(ctx);
    free(e);
    return NULL;
}

static int chain(SSL *s, unsigned char *p, int cap) {
    STACK_OF(X509) *certs = SSL_get_peer_cert_chain(s);
    int used = 0;
    for (int i = 0; i < sk_X509_num(certs); i++) {
        X509 *cert = sk_X509_value(certs, i);
        int len = i2d_X509(cert, NULL);
        if (len <= 0 || len > cap - used || i2d_X509(cert, &p) != len)
            return -1;
        used += len;
    }
    return used;
}

// Keep SSL_get_error and the failed operation on the same OS thread.
intptr_t ossl_step(Engine *e, int op, unsigned char *p, int n) {
    if (op == 0)
        return (intptr_t)begin(n);
    if (!e)
        return -1;
    SSL *s = e->ssl;
    int res;
    ERR_clear_error();
    switch (op) {
    case 1: res = SSL_do_handshake(s); break;
    case 2: res = SSL_read(s, p, n); break;
    case 3: res = SSL_write(s, p, n); break;
    case 4: return BIO_write(SSL_get_rbio(s), p, n);
    case 5: return BIO_ctrl_pending(SSL_get_wbio(s)) ? BIO_read(SSL_get_wbio(s), p, n) : 0;
    case 6: return chain(s, p, n);
    case 7: return SSL_version(s);
    case 8: return snprintf((char *)p, n, "%s", e->error);
    case 9: SSL_free(s); free(e); return 0;
    case 10:
        if (n < 2 || n > 256 || p[n-1] || memchr(p, 0, n-1))
            return -1;
        return SSL_set_tlsext_host_name(s, (char *)p);
    default: return -1;
    }
    if (res > 0)
        return res;
    int why = SSL_get_error(s, res);
    if (why == SSL_ERROR_WANT_READ) return -2;
    if (why == SSL_ERROR_WANT_WRITE) return -3;
    if (why == SSL_ERROR_ZERO_RETURN) return 0;
    unsigned long code = ERR_get_error();
    ERR_error_string_n(code, e->error, sizeof(e->error));
    if (ERR_GET_LIB(code) == ERR_LIB_SSL) {
        switch (ERR_GET_REASON(code)) {
        case SSL_R_UNSUPPORTED_PROTOCOL:
        case SSL_R_TLSV1_ALERT_PROTOCOL_VERSION:
        case SSL_R_LEGACY_SIGALG_DISALLOWED_OR_UNSUPPORTED:
            return -4;
        case SSL_R_TLSV1_ALERT_INTERNAL_ERROR: return -5;
        }
    }
    return -1;
}
