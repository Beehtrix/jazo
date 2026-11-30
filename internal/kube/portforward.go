// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package kube

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"
	"k8s.io/streaming/pkg/httpstream"
)

// ErrNoReadyPod is returned by PortForward when its selector matches no
// ready pod.
var ErrNoReadyPod = errors.New("aucun pod prêt")

// portForwardTimeout bounds the opening of a port-forward (a variable for
// the tests).
var portForwardTimeout = 30 * time.Second

// portForwardStopWait bounds the wait for the end of a forward in stop.
const portForwardStopWait = 5 * time.Second

// PortForward forwards a free local port, chosen by the system on 127.0.0.1,
// to port of the first ready pod matching labelSelector in namespace, as
// kubectl port-forward does. It returns the base URL of the local end
// (http://127.0.0.1:<port>) and stop, which closes the forward and waits for
// it; stop is idempotent. The kubelet carries the traffic into the network
// namespace of the pod: NetworkPolicies do not apply to it.
func (c *Client) PortForward(ctx context.Context, namespace, labelSelector string, port int) (string, func(), error) {
	pod, err := c.readyPod(ctx, namespace, labelSelector)
	if err != nil {
		return "", nil, err
	}
	if c.rest == nil {
		return "", nil, errors.New("transfert de port impossible : client construit sans kubeconfig")
	}
	rt, upgrader, err := spdy.RoundTripperFor(c.rest)
	if err != nil {
		return "", nil, fmt.Errorf("transfert de port vers %s/%s : %w", namespace, pod, err)
	}
	u := c.Typed.CoreV1().RESTClient().Post().Resource("pods").Namespace(namespace).Name(pod).SubResource("portforward").URL()
	dialer := spdy.NewDialerForStreaming(upgrader, &http.Client{Transport: rt}, http.MethodPost, u)
	return forward(ctx, dialer, namespace, pod, port)
}

// forward opens the forward through dialer to port of pod.
func forward(ctx context.Context, dialer httpstream.Dialer, namespace, pod string, port int) (string, func(), error) {
	stopCh, readyCh := make(chan struct{}), make(chan struct{})
	fw, err := portforward.NewOnAddressesForStreaming(dialer, []string{"127.0.0.1"}, []string{"0:" + strconv.Itoa(port)},
		stopCh, readyCh, io.Discard, io.Discard)
	if err != nil {
		return "", nil, fmt.Errorf("transfert de port vers %s/%s : %w", namespace, pod, err)
	}
	// fwErr is written before done is closed and read after.
	var fwErr error
	done := make(chan struct{})
	go func() {
		fwErr = fw.ForwardPorts()
		close(done)
	}()
	// Once stopped at the caller's request, the error of the forward is that
	// of its closing: of no use to the caller. The wait is bounded: closing
	// the SPDY connection must not hold the caller.
	stop := sync.OnceFunc(func() {
		close(stopCh)
		select {
		case <-done:
		case <-time.After(portForwardStopWait):
		}
	})
	timer := time.NewTimer(portForwardTimeout)
	defer timer.Stop()
	// Before readiness, ForwardPorts may be blocked in Dial, which has no
	// deadline and looks at stopCh only once it returns: on a timeout or a
	// cancellation, stopCh is closed without waiting and the goroutine ends
	// when Dial returns (it sends on no channel).
	select {
	case <-readyCh:
	case <-done:
		if fwErr == nil {
			fwErr = errors.New("interrompu avant d'être prêt")
		}
		return "", nil, fmt.Errorf("transfert de port vers %s/%s : %w", namespace, pod, fwErr)
	case <-ctx.Done():
		close(stopCh)
		return "", nil, ctx.Err()
	case <-timer.C:
		close(stopCh)
		return "", nil, fmt.Errorf("transfert de port vers %s/%s : pas prêt après %s", namespace, pod, portForwardTimeout)
	}
	ports, err := fw.GetPorts()
	if err != nil || len(ports) == 0 {
		stop()
		return "", nil, fmt.Errorf("transfert de port vers %s/%s : port local inconnu (%v)", namespace, pod, err)
	}
	return "http://127.0.0.1:" + strconv.Itoa(int(ports[0].Local)), stop, nil
}

// readyPod returns the name of the first running, ready pod of the selector
// that is not being deleted.
func (c *Client) readyPod(ctx context.Context, namespace, labelSelector string) (string, error) {
	lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pods, err := c.Typed.CoreV1().Pods(namespace).List(lctx, metav1.ListOptions{LabelSelector: labelSelector})
	if err != nil {
		return "", fmt.Errorf("lecture des pods de %s : %w", namespace, err)
	}
	for _, p := range pods.Items {
		if p.DeletionTimestamp == nil && p.Status.Phase == corev1.PodRunning && podReady(&p) {
			return p.Name, nil
		}
	}
	return "", fmt.Errorf("%w dans %s (sélecteur %s)", ErrNoReadyPod, namespace, labelSelector)
}

func podReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}
