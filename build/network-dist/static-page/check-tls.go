// Standalone Windows diagnostic. Uses the system trust store and sends no credentials.
package main

import (
    "context"
    "crypto/sha256"
    "crypto/tls"
    "crypto/x509"
    "errors"
    "fmt"
    "net"
    "net/http"
    "time"
)

func dates(c *x509.Certificate) {
    now := time.Now()
    fmt.Printf("  %s (от %s)\n", c.Subject.CommonName, c.Issuer.CommonName)
    fmt.Printf("  %s … %s\n", c.NotBefore.Local().Format(time.RFC3339), c.NotAfter.Local().Format(time.RFC3339))
    switch {
    case now.Before(c.NotBefore):
        fmt.Println("  Часы ПК показывают время ДО начала действия сертификата.")
    case now.After(c.NotAfter):
        fmt.Println("  По часам ПК срок действия сертификата уже истёк.")
    }
}

func check(direct bool) bool {
    t := &http.Transport{TLSHandshakeTimeout:8*time.Second, DisableKeepAlives:true}
    if direct {
        fmt.Println("\n2. Сравнение с VPS 195.208.2.195 с проверкой имени static-page.ru")
        t.DialContext=func(ctx context.Context, network, _ string)(net.Conn,error){
            return (&net.Dialer{}).DialContext(ctx,network,"195.208.2.195:443")
        }
    } else {
        fmt.Println("\n1. Обычное подключение Agentum к static-page.ru")
    }
    client:=http.Client{Transport:t,Timeout:12*time.Second,CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}}
    resp,err:=client.Get("https://static-page.ru/api/nodes")
    if err!=nil{
        fmt.Println("Ошибка:",err)
        var ve *tls.CertificateVerificationError
        if errors.As(err,&ve){
            for i,c:=range ve.UnverifiedCertificates{
                if i==0{fmt.Printf("  SHA256 %X\n",sha256.Sum256(c.Raw))}
                dates(c)
            }
        }
        return false
    }
    defer resp.Body.Close()
    cert:=resp.TLS.PeerCertificates[0]
    fmt.Printf("  SHA256 %X\n",sha256.Sum256(cert.Raw))
    dates(cert)
    if date,e:=http.ParseTime(resp.Header.Get("Date"));e==nil{
        fmt.Printf("  Часы ПК минус время сервера: %v\n",time.Since(date).Round(time.Second))
    }
    if resp.StatusCode==401{
        fmt.Println("  TLS в порядке. Ответ 401 ожидаем, запрос без ключа.")
        return true
    }
    fmt.Println("  TLS в порядке. Неожиданный ответ HTTP",resp.StatusCode)
    return false
}

func main(){
    fmt.Println("Agentum | Диагностика HTTPS без ключей и изменений настроек")
    fmt.Println("Часы Windows:",time.Now().Format(time.RFC3339))
    fmt.Println("Время UTC:   ",time.Now().UTC().Format(time.RFC3339))
    a,b:=check(false),check(true)
    switch{
    case a: fmt.Println("\nПовторите проверку подключения в Agentum.")
    case b: fmt.Println("\nПроверьте разрешение имени и маршрут через VPN на этом ПК.")
    default: fmt.Println("\nПроверьте дату и время Windows, синхронизацию часов и сеть.")
    }
    fmt.Println("Нажмите Enter для выхода.")
    fmt.Scanln()
}
